package upstream

import (
	"net/http"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// TestPaidTwinParsedFromV3Config ModelRateLimitCap.lines（freeId→paidId）必须被解析并落桶。
//
// 这是「免费额度撞顶 → 切付费兄弟型号」唯一的上游权威依据：官方客户端据此把
// 两个 id 并成一行菜单、额度用尽后自动切过去。此前网关完全不解析它，
// 只能靠「模型名 + -sg」猜，于是 CN 的 hy3→hy3-x 这类配对永远匹配不上。
func TestPaidTwinParsedFromV3Config(t *testing.T) {
	c := testClient(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/console/enterprises/personal/models"):
			return jsonResp(200, `{"code":0,"data":{"models":[
				{"id":"hy3","maxInputTokens":192000,"maxOutputTokens":64000}
			],"agents":[{"name":"cli","models":["hy3"]}]}}`), nil
		case strings.HasSuffix(r.URL.Path, "/v3/config"):
			return jsonResp(200, `{"code":0,"data":{"models":[
				{"id":"hy3","maxInputTokens":192000,"maxOutputTokens":64000},
				{"id":"hy3-x","maxInputTokens":192000,"maxOutputTokens":64000}
			],"productFeaturesConfig":{"ModelRateLimitCap":{"lines":[
				{"freeId":"hy3","paidId":"hy3-x"}
			]}}}}`), nil
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			return jsonResp(404, `{}`), nil
		}
	})
	a := &auth.Auth{UID: "u1", AccessToken: "at"}
	if _, err := c.FetchModels(a); err != nil {
		t.Fatalf("FetchModels: %v", err)
	}
	if got := c.PaidTwin("cn", "hy3"); got != "hy3-x" {
		t.Fatalf("PaidTwin(cn,hy3)=%q want hy3-x", got)
	}
	// 未声明的模型返回空串（不猜）。
	if got := c.PaidTwin("cn", "glm-5.3"); got != "" {
		t.Fatalf("PaidTwin(cn,glm-5.3)=%q want empty", got)
	}
	// 跨域不串味：global 桶没声明。
	if got := c.PaidTwin("global", "hy3"); got != "" {
		t.Fatalf("PaidTwin(global,hy3)=%q want empty (per-realm buckets)", got)
	}
}

// TestPaidTwinDroppedWhenNotDeclared 上游这一轮没声明时整体替换为空桶
// （不让上一轮的配对继续冒充当前事实）。
func TestPaidTwinDroppedWhenNotDeclared(t *testing.T) {
	declared := true
	c := testClient(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/console/enterprises/personal/models"):
			return jsonResp(200, `{"code":0,"data":{"models":[{"id":"hy3","maxInputTokens":192000,"maxOutputTokens":64000}],"agents":[{"name":"cli","models":["hy3"]}]}}`), nil
		case strings.HasSuffix(r.URL.Path, "/v3/config"):
			lines := `{}`
			if declared {
				lines = `{"ModelRateLimitCap":{"lines":[{"freeId":"hy3","paidId":"hy3-x"}]}}`
			}
			return jsonResp(200, `{"code":0,"data":{"models":[{"id":"hy3","maxInputTokens":192000,"maxOutputTokens":64000}],"productFeaturesConfig":`+lines+`}}`), nil
		default:
			return jsonResp(404, `{}`), nil
		}
	})
	a := &auth.Auth{UID: "u1", AccessToken: "at"}
	if _, err := c.FetchModels(a); err != nil {
		t.Fatalf("first FetchModels: %v", err)
	}
	if got := c.PaidTwin("cn", "hy3"); got != "hy3-x" {
		t.Fatalf("precondition: PaidTwin=%q want hy3-x", got)
	}
	declared = false
	if _, err := c.FetchModels(a); err != nil {
		t.Fatalf("second FetchModels: %v", err)
	}
	if got := c.PaidTwin("cn", "hy3"); got != "" {
		t.Fatalf("stale paid twin must be dropped, got %q", got)
	}
}

// TestPaidTwinIgnoresSelfAndEmpty paidId 为空或等于 freeId 的条目丢弃（不留噪声）。
func TestPaidTwinIgnoresSelfAndEmpty(t *testing.T) {
	got := paidTwinMap([]v3RateLimitLine{
		{FreeID: "a", PaidID: "a"},   // 自指
		{FreeID: "b", PaidID: ""},    // 空 paid
		{FreeID: "", PaidID: "c"},    // 空 free
		{FreeID: "hy3", PaidID: "hy3-x"},
	})
	if len(got) != 1 || got["hy3"] != "hy3-x" {
		t.Fatalf("paidTwinMap=%v want only hy3->hy3-x", got)
	}
	if paidTwinMap(nil) != nil {
		t.Fatal("empty lines must return nil")
	}
}
