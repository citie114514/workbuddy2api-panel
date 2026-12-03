package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// decodeUpstreamJSON 把出站请求体解析成 map（readUpstreamBody 已处理 gzip）。
func decodeUpstreamJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal upstream body: %v\n%s", err, raw)
	}
	return obj
}

// doAnthropicMessages 走 /v1/messages 主路径（Anthropic 翻译层），
// 与 doMessages 的 /v1/search/messages 是不同入口。
func doAnthropicMessages(t *testing.T, h *Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// chatToolUseSSE 上游返回一个工具调用（OpenAI Chat 流式帧）。
const chatToolUseSSE = `data: {"id":"c1","choices":[{"index":0,"delta":{"tool_calls":[` +
	`{"index":0,"id":"toolu_abc","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}}]}}]}` + "\n\n" +
	`data: {"id":"c1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}` + "\n\n" +
	"data: [DONE]\n\n"

// verdictSSE 分类器请求的流式回复。
const verdictSSE = `data: {"id":"v1","choices":[{"index":0,"delta":{"content":"{\"outcome\":\"not_flagged\",\"explanation\":\"read only\"}"}}]}` + "\n\n" +
	`data: {"id":"v1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
	"data: [DONE]\n\n"

// 客户端声明 safeguards 时，非流式响应必须带上 safeguard_results，
// 且 tool_uses 的键就是 tool_use id。
func TestAnthropicMessagesEmitsSafeguardResults(t *testing.T) {
	up := newSearchUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		probe := decodeUpstreamJSON(t, readUpstreamBody(r))
		w.Header().Set("Content-Type", "text/event-stream")
		if _, isMain := probe["tools"]; isMain {
			_, _ = w.Write([]byte(chatToolUseSSE))
			return
		}
		_, _ = w.Write([]byte(verdictSSE))
	})
	h := NewHandler(Config{
		Pool:     testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream: up,
	})

	body := `{"model":"deepseek-v4-flash","max_tokens":64,"stream":false,
		"safeguards":[{"type":"dangerous_tool_use"}],
		"tools":[{"name":"Bash","description":"run","input_schema":{"type":"object"}}],
		"messages":[{"role":"user","content":"list files"}]}`

	rec := doAnthropicMessages(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("response must be JSON: %v\n%s", err, rec.Body.String())
	}
	sg, ok := out["safeguard_results"].([]any)
	if !ok || len(sg) == 0 {
		t.Fatalf("safeguard_results missing: %s", rec.Body.String())
	}
	first, _ := sg[0].(map[string]any)
	if asString(first["type"]) != "dangerous_tool_use" {
		t.Fatalf("type=%v", first["type"])
	}
	status, _ := first["status"].(map[string]any)
	if asString(status["type"]) != "available" {
		t.Fatalf("status.type=%v", status["type"])
	}
	uses, _ := status["tool_uses"].(map[string]any)
	if len(uses) != 1 {
		t.Fatalf("tool_uses=%+v", uses)
	}
	verdict, ok := uses["toolu_abc"].(map[string]any)
	if !ok {
		t.Fatalf("toolu_abc missing from tool_uses: %+v", uses)
	}
	if asString(verdict["type"]) != "evaluated" || asString(verdict["outcome"]) != "not_flagged" {
		t.Fatalf("verdict=%+v", verdict)
	}
}

// 未声明 safeguards 时不能凭空多出字段——老客户端看到未知键可能报错。
func TestAnthropicMessagesNoSafeguardsWhenNotRequested(t *testing.T) {
	up := newSearchUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(chatToolUseSSE))
	})
	h := NewHandler(Config{
		Pool:     testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream: up,
	})
	body := `{"model":"deepseek-v4-flash","max_tokens":64,"stream":false,
		"messages":[{"role":"user","content":"hi"}]}`
	rec := doAnthropicMessages(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "safeguard_results") {
		t.Fatalf("safeguard_results leaked into a request that did not ask: %s", rec.Body.String())
	}
}

// 分类器不可用时必须回 unavailable（客户端据此回退本地分类器），
// 绝不能回一个假的 not_flagged——那等于把没审的动作当已审。
func TestSafeguardUnavailableOnClassifierFailure(t *testing.T) {
	up := newSearchUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		probe := decodeUpstreamJSON(t, readUpstreamBody(r))
		w.Header().Set("Content-Type", "text/event-stream")
		if _, isMain := probe["tools"]; isMain {
			_, _ = w.Write([]byte(chatToolUseSSE))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
	})
	h := NewHandler(Config{
		Pool:     testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999}),
		Upstream: up,
	})
	body := `{"model":"deepseek-v4-flash","max_tokens":64,"stream":false,
		"safeguards":[{"type":"dangerous_tool_use"}],
		"tools":[{"name":"Bash","description":"run","input_schema":{"type":"object"}}],
		"messages":[{"role":"user","content":"list files"}]}`
	rec := doAnthropicMessages(t, h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad JSON: %v", err)
	}
	sg, _ := out["safeguard_results"].([]any)
	if len(sg) == 0 {
		t.Fatal("safeguard_results missing")
	}
	status := sg[0].(map[string]any)["status"].(map[string]any)
	uses := status["tool_uses"].(map[string]any)
	verdict := uses["toolu_abc"].(map[string]any)
	if asString(verdict["type"]) != "unavailable" {
		t.Fatalf("classifier failure must yield unavailable, got %+v", verdict)
	}
}
