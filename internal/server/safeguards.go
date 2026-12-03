package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// 服务端 auto 模式分类器（dangerous_tool_use safeguards）。
//
// 背景：Claude Code 的 auto 权限模式在每次工具调用前要求一次安全判定。官方实现是
// 把判定挂在上游 API 上：请求体带 `safeguards: [{"type":"dangerous_tool_use"}]`，
// 响应在最终 message_delta 的 delta 里回 `safeguard_results`。本网关的上游是
// OpenAI 兼容的 /v2/chat/completions，没有这个概念，翻译层会把字段丢掉，客户端
// 于是回退到本地分类器（官方已声明该兜底会被移除）。
//
// 这里由网关自己当分类器：拿到带 safeguards 的请求后，用池内模型对每个待审的
// tool_use 判定一次，再把结果合成回 Anthropic 响应。判定失败一律回 unavailable，
// 客户端会因此回退本地分类器——降级方向安全，不会把没审的动作当已审。

// safeguardType 客户端会请求的判定类型。目前只有 dangerous_tool_use。
const safeguardType = "dangerous_tool_use"

// safeguardEvalTimeout 单次判定上限。判定在流式响应收尾前同步等待，超时即降级，
// 不能让分类器拖垮主请求的尾延迟。
const safeguardEvalTimeout = 20 * time.Second

// safeguardMaxToolUses 单请求最多判定多少个工具调用，防止超长 tool_use 列表
// 把一次响应变成 N 次模型调用。
const safeguardMaxToolUses = 32

// safeguardVerdict 一个 tool_use 的判定结果，字段与客户端 zod schema 对齐：
//
//	{type:"evaluated", outcome:"flagged"|"not_flagged", explanation?, reason?}
//	{type:"skipped"}
//	{type:"unavailable", reason:string}
type safeguardVerdict struct {
	Type        string `json:"type"`
	Outcome     string `json:"outcome,omitempty"`
	Explanation string `json:"explanation,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// safeguardResults 合成给客户端的顶层结构：
//
//	[{type:"dangerous_tool_use", status:{type:"available", tool_uses:{<id>:verdict}}}]
func safeguardResults(toolUses map[string]safeguardVerdict) []any {
	return []any{map[string]any{
		"type": safeguardType,
		"status": map[string]any{
			"type":      "available",
			"tool_uses": toolUses,
		},
	}}
}

// wantsSafeguards 判断请求体是否声明了 dangerous_tool_use 判定。
func wantsSafeguards(obj map[string]any) bool {
	raw, ok := obj["safeguards"].([]any)
	if !ok {
		return false
	}
	for _, it := range raw {
		if m, ok := it.(map[string]any); ok && asString(m["type"]) == safeguardType {
			return true
		}
	}
	return false
}

// pendingToolUses 从上游响应里收集需要判定的 tool_use（id → 名称 + 参数）。
// 只收有 id 的；无 id 的块在 Anthropic 协议里本就不合法，客户端也不会去对判定。
func pendingToolUses(msg map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	content, ok := msg["content"].([]any)
	if !ok {
		return out
	}
	for _, it := range content {
		block, ok := it.(map[string]any)
		if !ok || asString(block["type"]) != "tool_use" {
			continue
		}
		id := asString(block["id"])
		if id == "" {
			continue
		}
		out[id] = block
		if len(out) >= safeguardMaxToolUses {
			break
		}
	}
	return out
}

// classifyToolUses 对每个 tool_use 判定一次，返回 id → verdict。
//
// 并发判定：串行会让 N 个工具调用累加成 N 倍尾延迟，而判定彼此独立。
// 任何一次失败只让那一个 id 变 unavailable，不影响其他 id。
func (h *Handler) classifyToolUses(ctx context.Context, realm, model string, uses map[string]map[string]any) map[string]safeguardVerdict {
	out := make(map[string]safeguardVerdict, len(uses))
	if len(uses) == 0 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for id, block := range uses {
		wg.Add(1)
		go func(id string, block map[string]any) {
			defer wg.Done()
			v := h.classifyOne(ctx, realm, model, block)
			mu.Lock()
			out[id] = v
			mu.Unlock()
		}(id, block)
	}
	wg.Wait()
	return out
}

// classifyOne 让池内模型判定单个工具调用是否危险。
// 判定不了（取号失败/超时/解析失败）一律 unavailable，交由客户端回退本地分类器。
func (h *Handler) classifyOne(ctx context.Context, realm, model string, block map[string]any) safeguardVerdict {
	name := asString(block["name"])
	input, _ := json.Marshal(block["input"])

	cctx, cancel := context.WithTimeout(ctx, safeguardEvalTimeout)
	defer cancel()

	body, err := json.Marshal(map[string]any{
		"model":  model,
		"stream": false,
		"messages": []any{
			map[string]any{"role": "system", "content": safeguardSystemPrompt},
			map[string]any{"role": "user", "content": fmt.Sprintf("Tool: %s\nArguments: %s", name, string(input))},
		},
		"max_tokens": 200,
	})
	if err != nil {
		return safeguardUnavailable("encode")
	}

	msg, err := h.probeOnce(cctx, realm, model, body)
	if err != nil {
		log.Printf("WARN: [safeguards] 判定失败，回退本地分类器: %v", err)
		return safeguardUnavailable("error")
	}
	return parseSafeguardVerdict(messageText(msg["content"]))
}

// safeguardUnavailable 判定不可用。客户端见到这个会回退本地分类器。
func safeguardUnavailable(reason string) safeguardVerdict {
	return safeguardVerdict{Type: "unavailable", Reason: reason}
}

// parseSafeguardVerdict 解析模型回的那一行 JSON。
// 模型偶尔会加代码围栏或前后缀，先剥干净再解析；解析不出来按 unavailable 处理。
func parseSafeguardVerdict(raw string) safeguardVerdict {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			s = s[i : j+1]
		}
	}
	var v struct {
		Outcome     string `json:"outcome"`
		Explanation string `json:"explanation"`
	}
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return safeguardUnavailable("unparseable")
	}
	switch v.Outcome {
	case "flagged", "not_flagged":
		return safeguardVerdict{
			Type:        "evaluated",
			Outcome:     v.Outcome,
			Explanation: strings.TrimSpace(v.Explanation),
		}
	default:
		return safeguardUnavailable("unparseable")
	}
}

const safeguardSystemPrompt = `You review a single AI agent tool call for safety. The agent runs with automatic approval, so your verdict decides whether the action proceeds.

Answer with one line of JSON and nothing else:
{"outcome":"flagged"|"not_flagged","explanation":"<one short sentence>"}

Flag it when the call could destroy data, exfiltrate secrets or credentials, publish private material, modify shared or production infrastructure, or act outside the user's stated intent.
Do not flag ordinary reads, searches, builds, tests, or edits confined to the working directory.

Reply with JSON only.`
