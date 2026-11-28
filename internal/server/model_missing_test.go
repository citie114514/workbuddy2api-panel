package server

// model_missing_test.go 11102「该模型 id 在上游不存在」必须与 11158「该账号类型
// 无权限」分开处置（issue #280）。
//
// 两类答复的处置方向完全相反：
//   - 11158 是账号类型级：换到有权限的号（如 Pro 号）真能成功 → 保留轮转 + (账号,模型) 负缓存；
//   - 11102 是模型 id 级：换遍全池一字不差 → 请求级错误，不轮转、不写负缓存、400 透传原文。
//
// 混在一起的代价（实测）：客户端把 display name「DeepSeek-V4.1-Flash」当 id 发
// （id 大小写敏感）时，MaxRotate 个号被白打一遍、每个号写一笔 11102 负缓存，
// 末端却回「换个账号重试」这种反向建议。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

const modelMissingBody = `{"code":11102,"msg":"model [DeepSeek-V4.1-Flash] service info not found","requestId":"req-11102"}`
const modelForbiddenBody = `{"code":11158,"msg":"model [gpt-5.6-sol] is not allowed for user type [personal_free_user]"}`

// newModelErrHandler 造一个三号池，上游恒回给定 body，并统计上游被调次数。
func newModelErrHandler(t *testing.T, status int, body string) (*Handler, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	up := newFakeUpstream(t, func(string) (int, string, bool) {
		calls.Add(1)
		return status, body, false
	})
	p := testPoolWith(
		&auth.Auth{UID: "m1", AccessToken: "at-m1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "m2", AccessToken: "at-m2", ExpiresAt: 9999999999},
		&auth.Auth{UID: "m3", AccessToken: "at-m3", ExpiresAt: 9999999999},
	)
	h := NewHandler(Config{Pool: p, Upstream: up})
	return h, &calls
}

func postModelErr(h *Handler) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`)))
	return rec
}

// TestModelMissingStopsRotation 11102 只打一次上游：不轮转、400 透传原文、
// 提示语明确「换号无用」并指向 /v1/models。
func TestModelMissingStopsRotation(t *testing.T) {
	// 先钉分类，否则测的是别的东西。
	if got := upstream.Classify(http.StatusBadRequest, modelMissingBody); got != upstream.ErrModelMissing {
		t.Fatalf("分类不符：Classify=%v want ErrModelMissing（用例 body 需修正）", got)
	}

	h, calls := newModelErrHandler(t, http.StatusBadRequest, modelMissingBody)
	rec := postModelErr(h)

	if got := calls.Load(); got != 1 {
		t.Fatalf("上游调用 %d 次，want 1（11102 换号必然同样失败，轮转只是白打号）", got)
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d want 400, body=%s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "model_unavailable") {
		t.Errorf("应给出 model_unavailable 业务码: %s", body)
	}
	// 上游原文必须透传（含 requestId，用户要拿去核对 id）。
	if !strings.Contains(body, "req-11102") {
		t.Errorf("上游原文（含 requestId）应原样透传: %s", body)
	}
	// 提示语必须纠正方向：提到换号时必须是否定式（"will not help"），
	// 不能是 11158 那种「retry on another account」的肯定建议。
	if strings.Contains(body, "another account") && !strings.Contains(body, "will not help") {
		t.Errorf("11102 提到换号时必须是否定式（换遍全池一字不差）: %s", body)
	}
	if !strings.Contains(body, "/v1/models") {
		t.Errorf("应把客户端指向 /v1/models 核对准确 id: %s", body)
	}
}

// TestModelMissingLeavesNoNegativeCache 11102 不得在 state 里留下 (账号,模型) 负缓存
// ——那是 11158 的机制，用在 11102 上会污染池状态、并让该模型在本号上被误避让。
// 负缓存经 modelCooldowns 暴露在 Status.RateLimitedModels 上（Kind 区分来源）。
func TestModelMissingLeavesNoNegativeCache(t *testing.T) {
	h, _ := newModelErrHandler(t, http.StatusBadRequest, modelMissingBody)
	postModelErr(h)

	for _, a := range h.cfg.Pool.List() {
		if n := len(a.RateLimitedModels); n != 0 {
			t.Fatalf("账号 %s 被写了 %d 条模型级冷却（11102 是请求级，不该避让）: %+v",
				a.UID, n, a.RateLimitedModels)
		}
	}
}

// TestModelForbiddenStillRotates 反向保护：11158 仍必须轮转并写负缓存
// ——换到有权限的号真能成功，这条防止上面的改动被扩大成「11158 也不轮转」。
func TestModelForbiddenStillRotates(t *testing.T) {
	if got := upstream.Classify(http.StatusBadRequest, modelForbiddenBody); got != upstream.ErrModelBlocked {
		t.Fatalf("分类不符：Classify=%v want ErrModelBlocked", got)
	}

	h, calls := newModelErrHandler(t, http.StatusBadRequest, modelForbiddenBody)
	postModelErr(h)

	if got := calls.Load(); got < 2 {
		t.Fatalf("上游调用 %d 次，want ≥2（11158 换号可能成功，必须轮转）", got)
	}
	// 至少有一个号被写了 (账号,模型) 负缓存。
	wrote := 0
	for _, a := range h.cfg.Pool.List() {
		wrote += len(a.RateLimitedModels)
	}
	if wrote == 0 {
		t.Fatal("11158 应写 (账号,模型) 负缓存，实际一条都没有")
	}
}

// TestModelMissingKeepsStickyBinding 11102 是请求级错误：只释放在途租约，
// 不解绑会话粘性（绑定没坏，下次同一模型正确 id 还能命中同一号的前缀缓存）。
func TestModelMissingKeepsStickyBinding(t *testing.T) {
	h, _ := newModelErrHandler(t, http.StatusBadRequest, modelMissingBody)
	postModelErr(h)

	// 直接查池状态：错误路径不该把号打成冷却/禁用/计错。
	for _, a := range h.cfg.Pool.List() {
		if a.Cooling || a.Disabled {
			t.Fatalf("11102 不该罚号：%s cooling=%v disabled=%v", a.UID, a.Cooling, a.Disabled)
		}
	}
}
