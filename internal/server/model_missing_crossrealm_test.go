package server

// model_missing_crossrealm_test.go 11102 的两层语义：**同域内**是模型级答复
// （换号无用），**跨域**仍是「该换域再试」的信号。
//
// 这条边界容易被一次改动抹掉，所以单独钉住：
//   - 上游模型目录按域分开，同一个裸模型名可能只在 global 有、cn 没有
//     （实测 deepseek-v4.1-flash-sg）；
//   - 裸名请求默认按 cn 路由 → cn 必然 11102 → 跨域回退（issue #135）应接手；
//   - 但跨域**只做一次**：两个域都试过之后才按请求级错误终止，不能无限换域。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestModelMissingCrossRealmTriesOnce 两个域都 11102 → 各打一次就终止，
// 不是每个域都轮转 MaxRotate 个号。
func TestModelMissingCrossRealmTriesOnce(t *testing.T) {
	var cnCalls, glCalls atomic.Int32
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		if authz == "Bearer at-cn" {
			cnCalls.Add(1)
		} else {
			glCalls.Add(1)
		}
		return 400, `{"code":11102,"msg":"model [no-such-model] service info not found"}`, false
	})
	p := newRealmPool(t)
	p.SetCrossDomainFallback(true)
	h := NewHandler(Config{Pool: p, Upstream: up})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"no-such-model","messages":[{"role":"user","content":"hi"}]}`)))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d want 400, body=%s", rec.Code, rec.Body)
	}
	if got := cnCalls.Load(); got != 1 {
		t.Errorf("cn 域上游调用 %d 次，want 1（同域内换号无用）", got)
	}
	if got := glCalls.Load(); got != 1 {
		t.Errorf("global 域上游调用 %d 次，want 1（跨域只试一次）", got)
	}
	if !strings.Contains(rec.Body.String(), "model_unavailable") {
		t.Errorf("应给出 model_unavailable: %s", rec.Body)
	}
}

// TestModelMissingCrossRealmDisabledStopsImmediately 跨域回退关闭时，11102
// 立刻终止（不回退），这是「裸名不绑定单一域」开关的既有语义。
func TestModelMissingCrossRealmDisabledStopsImmediately(t *testing.T) {
	var cnCalls, glCalls atomic.Int32
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		if authz == "Bearer at-cn" {
			cnCalls.Add(1)
		} else {
			glCalls.Add(1)
		}
		return 400, `{"code":11102,"msg":"model [no-such-model] service info not found"}`, false
	})
	p := newRealmPool(t) // 不开启 cross_domain_fallback
	h := NewHandler(Config{Pool: p, Upstream: up})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"no-such-model","messages":[{"role":"user","content":"hi"}]}`)))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d want 400, body=%s", rec.Code, rec.Body)
	}
	if got := glCalls.Load(); got != 0 {
		t.Errorf("开关关闭时不该跨域，global 调用 %d 次", got)
	}
}

// TestModelMissingExplicitRealmNoCrossRealm 显式 cn: 前缀永不跨域
// （前缀就是「我就走这个域」的承诺，回退会违背它）。
func TestModelMissingExplicitRealmNoCrossRealm(t *testing.T) {
	var glCalls atomic.Int32
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		if authz != "Bearer at-cn" {
			glCalls.Add(1)
		}
		return 400, `{"code":11102,"msg":"model [no-such-model] service info not found"}`, false
	})
	p := newRealmPool(t)
	p.SetCrossDomainFallback(true) // 即使开了也不该对显式前缀生效
	h := NewHandler(Config{Pool: p, Upstream: up})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"cn:no-such-model","messages":[{"role":"user","content":"hi"}]}`)))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code=%d want 400, body=%s", rec.Code, rec.Body)
	}
	if got := glCalls.Load(); got != 0 {
		t.Errorf("显式 cn: 前缀不该跨域，global 调用 %d 次", got)
	}
}
