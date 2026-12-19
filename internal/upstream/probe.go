package upstream

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// ProbeResult 一次模型可用性探活的结论。
//
// 判据照抄上游的零成本探活实测（https://github.com/2424830124/dsh-workbuddy 的
// docs/workbuddy-protocol.md §4.9）：发一个**最小**请求，用上游拒绝/放行的形态判断
// 模型当前是否可调用，不真的产生计费输出。
type ProbeResult struct {
	// Status 结论：alive（模型存在且可调用）/ model_missing（11102）/ plan_denied
	// （11158）/ unknown（探活本身失败或响应无法判定，不据此改判可用性）。
	Status string
	// Detail 上游原文（截断），用于日志与面板展示。
	Detail string
	// ResetAt 上游给的额度/重置时刻（零值 = 没给）。
	ResetAt time.Time
}

// ProbeModel 主动探活一个 (域, 模型) 当前是否可用。
//
// 与真实请求的区别：
//   - 请求体刻意取最小（CN `messages:[]`；global 补一条空 system 以满足「首条必须是
//     system」的形状要求），不携带客户端的完整上下文，多数模型在**校验阶段**就返回
//     11133/11151，不启动生成、不计费；
//   - 结论只用于「模型/套餐可用性」判断，**不写任何账号冷却**：探活失败不是账号问题，
//     走本函数的调用方（可用性台账 / 面板）自行决定如何处置，绝不喂熔断或换号逻辑。
//
// realm 为空按 CN 处理（与其它路径的裸名口径一致）。model 为裸模型名（不带 realm 前缀）。
func (c *Client) ProbeModel(ctx context.Context, a *auth.Auth, realm, model string) ProbeResult {
	if c == nil || model == "" {
		return ProbeResult{Status: "unknown", Detail: "empty model"}
	}
	if realm == "" {
		realm = "cn"
	}
	// 探活 body：CN 用空 messages；global 用一条空 system（形状要求，否则一律 11128，
	// 拿不到任何可用性信息）。
	body := `{"model":"` + escapeJSON(model) + `","messages":[],"stream":true}`
	if realmKey(realm) == "global" {
		body = `{"model":"` + escapeJSON(model) + `","messages":[{"role":"system","content":""}],"stream":true,"max_tokens":1}`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatBase(a)+"/v2/chat/completions",
		strings.NewReader(body))
	if err != nil {
		return ProbeResult{Status: "unknown", Detail: "request build failed: " + err.Error()}
	}
	c.ChatHeaders(req, a, "", ChatMeta{ConversationID: "probe"})
	resp, err := c.chatHTTP().Do(req)
	if err != nil {
		return ProbeResult{Status: "unknown", Detail: "transport error: " + err.Error()}
	}
	defer resp.Body.Close()
	raw, rerr := readAllLimited(resp.Body, 1<<20)
	if rerr != nil {
		return ProbeResult{Status: "unknown", Detail: "read error: " + rerr.Error()}
	}
	return classifyProbe(resp.StatusCode, string(raw))
}

// classifyProbe 把探活响应折成 ProbeResult。判据（上游实测）：
//   - 11102「service info not found」→ model_missing；
//   - 11158「not allowed for user type」→ plan_denied；
//   - 11133/11151/2xx → 走到了参数层或真的生成，说明模型存在 → alive；
//   - 11128 通道被拦、6020/6021 排队等 → 无法判定，返回 unknown（不据此改判可用性）。
//
// 判据按业务码/文案取，不看 HTTP 状态码：探活请求带 stream:true，上游把
// 11102/11158 这类业务错误也常以 HTTP 200 + JSON 信封返回（实测 hy3 返回
// 200 {"code":11158,"msg":"model [hy3] is not allowed for user type
// [personal_free_user]"}）。IsModelBlocked 只认 400/404（那是普通 chat 路径的
// 口径），直接套用会把 11158 误判成 alive。
func classifyProbe(status int, body string) ProbeResult {
	detail := truncate(body, 200)
	code, msg := probeBusinessFields(body)
	lowerMsg := strings.ToLower(msg)
	if code == modelBlockCode || strings.Contains(lowerMsg, modelBlockMsgMarker) {
		return ProbeResult{Status: "model_missing", Detail: truncate(body, 200)}
	}
	if code == modelForbiddenCode || strings.Contains(lowerMsg, modelForbiddenMsgMarker) {
		return ProbeResult{Status: "plan_denied", Detail: detail}
	}
	// 参数层错误（探活体刻意不合规）：模型存在且走到了校验 → alive。
	if code == "11133" || code == "11151" {
		return ProbeResult{Status: "alive", Detail: detail}
	}
	// 模型级限流：模型存在，只是当前被限流；带上游给的重置时刻（若有）。
	if IsModelRateLimit(body) {
		if at, ok := ParseRateReset(body); ok {
			return ProbeResult{Status: "alive", Detail: detail, ResetAt: at}
		}
		return ProbeResult{Status: "alive", Detail: detail}
	}
	// 以下都不是「模型不可用」的确定性证据，一律 unknown（不据此改判可用性）：
	// 通道被拦 11128、排队 6020/6021、容量繁忙 14003、提供方暂不可用 11134，
	// 以及账号级错误（402 积分、12153 会话失效、11140 风控等）。
	if IsModelBusy(body) || IsModelUnavailable(body) || hasBusinessCode(body, "11128") ||
		hasBusinessCode(body, "6020") || hasBusinessCode(body, "6021") {
		return ProbeResult{Status: "unknown", Detail: detail}
	}
	if status == http.StatusOK && code == "" {
		// 真的走通了（流式正文或空响应）：模型可调用。
		return ProbeResult{Status: "alive", Detail: detail}
	}
	return ProbeResult{Status: "unknown", Detail: detail}
}

// probeBusinessFields 从探活响应里取业务 code/消息：既覆盖纯 JSON 信封，
// 也覆盖 SSE 行（data: {...}）。
func probeBusinessFields(body string) (code, msg string) {
	if c, m := modelBlockFields(body); c != "" || m != "" {
		return c, m
	}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
		if line == "" || line == "[DONE]" {
			continue
		}
		if c, m := modelBlockFields(line); c != "" || m != "" {
			return c, m
		}
	}
	return "", ""
}

// escapeJSON 对模型名做最小转义（模型名里不应出现这些字符，但探活体要能安全拼接）。
func escapeJSON(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		case '<', '>', '&':
			b.WriteString("\\u" + map[rune]string{'<': "003c", '>': "003e", '&': "0026"}[r])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// readAllLimited 带长度上限的 body 读取（探活响应可能带上游大段错误页）。
func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, limit))
}
