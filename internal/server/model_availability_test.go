package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/modelavail"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// TestModelAvailabilityRealmFromAccount 11158/11102 必须按**账号实际所在的域**记账，
// 不能从模型名推断。
//
// 回归背景：applyErrorPolicy 的调用方传的是 bareModel（realm 前缀已在 chat 入口剥掉），
// 早期实现在 observeModelDenied 里对 bareModel 再调一次 resolveModelDetail，
// 恒定得到 cn —— global 域的 11158 因此被记到 cn 名下：global 模型永远等不到
// 「不可用」判定，而 cn 侧凭空多出一条「套餐无权」。
func TestModelAvailabilityRealmFromAccount(t *testing.T) {
	reg := modelavail.New(time.Hour, time.Hour, 1) // 阈值 1：单次即升级，聚焦 realm 归属
	p := testPoolWith(
		&auth.Auth{UID: "cn1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.codebuddy.cn"},
		&auth.Auth{UID: "gl1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"},
	)
	h := NewHandler(Config{Pool: p, Upstream: upstream.New(), ModelAvailability: reg})

	// 让两个账号的 realm 落到池状态里（auth.Realm() 由 Domain 计算）。
	if st, ok := p.Status("gl1"); !ok || st.Realm != "global" {
		t.Fatalf("precondition: gl1 realm=%q want global", st.Realm)
	}

	h.applyErrorPolicy("gl1", upstream.ErrModelBlocked,
		`{"code":11158,"msg":"model [gpt-6-sol] is not allowed for user type [personal_free_user]"}`, "gpt-6-sol", nil)

	if v := reg.Verdict("global", "gpt-6-sol"); v.Available() {
		t.Fatalf("global:gpt-6-sol should be marked unavailable, got %+v", v)
	}
	if v := reg.Verdict("cn", "gpt-6-sol"); v.Known {
		t.Fatalf("cn:gpt-6-sol must NOT be marked (realm must come from the account), got %+v", v)
	}
}

// TestModelAvailabilityMissingSingleHit 11102 是模型 id 级答复：单账号命中即成立。
func TestModelAvailabilityMissingSingleHit(t *testing.T) {
	reg := modelavail.New(time.Hour, time.Hour, 5)
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: upstream.New(), ModelAvailability: reg})

	h.applyErrorPolicy("u1", upstream.ErrModelMissing,
		`{"code":11102,"msg":"model [hy3] service info not found"}`, "hy3", nil)

	if v := reg.Verdict("cn", "hy3"); v.Available() || v.Status != modelavail.StatusModelMissing {
		t.Fatalf("want cn:hy3 model_missing, got %+v", v)
	}
}

// TestModelAvailabilityQuotaNotRecorded 6004 配额限流不是「模型不可用」：
// 它的处置是换等价型号（pool.ModelFallbackTarget），不该进可用性台账。
func TestModelAvailabilityQuotaNotRecorded(t *testing.T) {
	reg := modelavail.New(time.Hour, time.Hour, 1)
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: upstream.New(), ModelAvailability: reg})

	h.applyErrorPolicy("u1", upstream.ErrSoftRate,
		`{"code":6004,"msg":"model usage limit reached, 将在 2026-12-19 00:00:00 重置"}`, "deepseek-v4.1-flash", nil)

	if v := reg.Verdict("cn", "deepseek-v4.1-flash"); v.Known {
		t.Fatalf("6004 must not enter the availability ledger, got %+v", v)
	}
}

// TestModelAvailabilityNilRegistryIsSafe 未装配台账时观测函数必须是空操作（零回归）。
func TestModelAvailabilityNilRegistryIsSafe(t *testing.T) {
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: upstream.New()})
	h.applyErrorPolicy("u1", upstream.ErrModelMissing, `{"code":11102}`, "hy3", nil)
	h.observeModelOK("cn", "hy3") // 不 panic 即通过
}

// TestModelProbeRespectsSwitches 配置开关：models.availability.enabled=false 时
// /model_probe 返回 403 model_availability_disabled（不打上游）；只关 probe_enabled
// 返回 403 model_probe_disabled，被动观测不受影响。
func TestModelProbeRespectsSwitches(t *testing.T) {
	reg := modelavail.New(time.Hour, time.Hour, 2)
	reg.Configure(false, true, time.Hour, time.Hour, 2)
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: upstream.New(), ModelAvailability: reg})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/model_probe", strings.NewReader(`{"model":"hy3"}`)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "model_availability_disabled") {
		t.Fatalf("disabled ledger: code=%d body=%s", rec.Code, rec.Body.String())
	}

	reg.Configure(true, false, time.Hour, time.Hour, 2)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/model_probe", strings.NewReader(`{"model":"hy3"}`)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "model_probe_disabled") {
		t.Fatalf("probe disabled: code=%d body=%s", rec.Code, rec.Body.String())
	}
}
