package upstream

import (
	"testing"
)

// TestClassifyProbeBusinessCodes 探活结论按业务码判定，不看 HTTP 状态码：
// 上游对 stream:true 的业务错误常回 200 + JSON 信封（实测 hy3 → 200/11158）。
func TestClassifyProbeBusinessCodes(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"11102 missing on 200", 200, `{"code":11102,"msg":"model [x] service info not found"}`, "model_missing"},
		{"11102 missing on 400", 400, `{"code":11102,"msg":"model [x] service info not found"}`, "model_missing"},
		{"11158 denied on 200 (real shape)", 200, `{"code":11158,"msg":"model [hy3] is not allowed for user type [personal_free_user]"}`, "plan_denied"},
		{"11158 denied on 400", 400, `{"code":11158,"msg":"model [hy3] is not allowed for user type [personal_free_user]"}`, "plan_denied"},
		{"11158 SSE data line", 200, "data: {\"code\":11158,\"msg\":\"model [hy3] is not allowed for user type [personal_free_user]\"}\n\n", "plan_denied"},
		{"11133 param error = alive", 400, `{"code":11133,"msg":"messages is empty"}`, "alive"},
		{"11151 param error = alive", 400, `{"code":11151,"msg":"invalid params"}`, "alive"},
		{"200 empty = alive", 200, `{"choices":[]}`, "alive"},
		{"11128 channel refused = unknown", 400, `{"code":11128,"msg":"request illegal"}`, "unknown"},
		{"6021 queue = unknown", 429, `{"code":6021,"msg":"queue full"}`, "unknown"},
		{"14003 busy = unknown", 429, `{"code":14003,"msg":"model busy"}`, "unknown"},
		{"402 credit = unknown", 402, `{"code":14018,"msg":"credit exhausted"}`, "unknown"},
		{"html error page = unknown", 502, `<html>bad gateway</html>`, "unknown"},
	}
	for _, tc := range cases {
		got := classifyProbe(tc.status, tc.body)
		if got.Status != tc.want {
			t.Errorf("%s: status=%q want %q (detail=%q)", tc.name, got.Status, tc.want, got.Detail)
		}
	}
}

// TestClassifyProbeRateLimitAlive 模型级限流说明模型存在 → alive，并带上重置时刻。
func TestClassifyProbeRateLimitAlive(t *testing.T) {
	got := classifyProbe(429, `{"code":6004,"msg":"model usage limit reached, 将在 2026-12-20 00:00:00 重置"}`)
	if got.Status != "alive" {
		t.Fatalf("rate-limited model should be alive, got %+v", got)
	}
}
