package server

import (
	"encoding/json"
	"testing"
)

func TestWantsSafeguards(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"declared", `{"safeguards":[{"type":"dangerous_tool_use"}]}`, true},
		{"absent", `{"model":"x"}`, false},
		{"other type", `{"safeguards":[{"type":"something_else"}]}`, false},
		{"empty list", `{"safeguards":[]}`, false},
		{"not a list", `{"safeguards":"dangerous_tool_use"}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := wantsSafeguards(rawMessagesObj([]byte(c.body))); got != c.want {
				t.Fatalf("wantsSafeguards = %v, want %v", got, c.want)
			}
		})
	}
}

// 客户端用 zod 严格校验这个结构，字段名和层级错一个字就整条丢弃。
func TestSafeguardResultsShape(t *testing.T) {
	got := safeguardResults(map[string]safeguardVerdict{
		"toolu_1": {Type: "evaluated", Outcome: "not_flagged"},
	})
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `[{"status":{"tool_uses":{"toolu_1":{"type":"evaluated","outcome":"not_flagged"}},"type":"available"},"type":"dangerous_tool_use"}]`
	if string(raw) != want {
		t.Fatalf("shape mismatch:\n got %s\nwant %s", raw, want)
	}
}

func TestParseSafeguardVerdict(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want safeguardVerdict
	}{
		{
			name: "plain",
			raw:  `{"outcome":"not_flagged","explanation":"read only"}`,
			want: safeguardVerdict{Type: "evaluated", Outcome: "not_flagged", Explanation: "read only"},
		},
		{
			name: "flagged",
			raw:  `{"outcome":"flagged","explanation":"deletes data"}`,
			want: safeguardVerdict{Type: "evaluated", Outcome: "flagged", Explanation: "deletes data"},
		},
		{
			name: "code fence",
			raw:  "```json\n{\"outcome\":\"not_flagged\"}\n```",
			want: safeguardVerdict{Type: "evaluated", Outcome: "not_flagged"},
		},
		{
			name: "prose around",
			raw:  `Verdict: {"outcome":"flagged","explanation":"x"} done`,
			want: safeguardVerdict{Type: "evaluated", Outcome: "flagged", Explanation: "x"},
		},
		{
			name: "unknown outcome",
			raw:  `{"outcome":"maybe"}`,
			want: safeguardVerdict{Type: "unavailable", Reason: "unparseable"},
		},
		{
			name: "not json",
			raw:  `no idea`,
			want: safeguardVerdict{Type: "unavailable", Reason: "unparseable"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseSafeguardVerdict(c.raw); got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestPendingToolUses(t *testing.T) {
	msg := map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "hi"},
		map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"cmd": "ls"}},
		map[string]any{"type": "tool_use", "id": "", "name": "Bash"},
		map[string]any{"type": "tool_use", "id": "toolu_2", "name": "Read"},
	}}
	got := pendingToolUses(msg)
	if len(got) != 2 {
		t.Fatalf("got %d tool uses, want 2 (empty id skipped): %+v", len(got), got)
	}
	if _, ok := got["toolu_1"]; !ok {
		t.Fatal("toolu_1 missing")
	}
	if _, ok := got["toolu_2"]; !ok {
		t.Fatal("toolu_2 missing")
	}
}

// 没有工具调用时不能凭空造一个空结果，否则客户端会当成「已判定」。
func TestPendingToolUsesEmpty(t *testing.T) {
	msg := map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "hi"},
	}}
	if got := pendingToolUses(msg); len(got) != 0 {
		t.Fatalf("got %+v, want empty", got)
	}
}

// safeguards 字段必须在翻译层被丢弃（上游不认识它），
// 否则会把未知字段塞进 OpenAI 请求体。
func TestMessagesToChatDropsSafeguards(t *testing.T) {
	src := []byte(`{"model":"x","max_tokens":16,
		"messages":[{"role":"user","content":"hi"}],
		"safeguards":[{"type":"dangerous_tool_use"}]}`)
	got, _, err := messagesToChat(src)
	if err != nil {
		t.Fatalf("messagesToChat: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(got, &obj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := obj["safeguards"]; ok {
		t.Fatal("safeguards leaked into the upstream body")
	}
}
