package pool

import "testing"

// TestModelFallbackPrefersUpstreamPaidTwin 上游声明的 freeId→paidId 优先于
// 「模型名 + -sg」后缀规则。
//
// 背景：官方客户端撞免费额度上限后切付费兄弟型号，配对关系来自 /v3/config 的
// ModelRateLimitCap.lines（freeId→paidId）。CN 侧 hy3 的付费兄弟是 hy3-x，
// 与 -sg 命名毫无关系——只靠后缀猜永远匹配不上，这就是「额度超限后没有自动换到
// 付费档」的根因。
func TestModelFallbackPrefersUpstreamPaidTwin(t *testing.T) {
	p := New("")
	// 目录里同时存在一个 -sg 变体（后缀规则本会命中它），用于证明声明优先。
	p.SetModelRateOf(func(realm, model string) string {
		if realm == "cn" && (model == "hy3-sg" || model == "hy3-x") {
			return "0.29"
		}
		return ""
	})
	p.SetPaidTwinOf(func(realm, model string) string {
		if realm == "cn" && model == "hy3" {
			return "hy3-x"
		}
		return ""
	})
	p.SetModelFallback(true, nil)

	fb, ok := p.ModelFallbackTarget("cn", "hy3")
	if !ok || fb != "hy3-x" {
		t.Fatalf("want upstream-declared hy3-x, got %q ok=%v", fb, ok)
	}
}

// TestModelFallbackFallsBackToSuffixRule 上游没有声明时仍走 -sg 后缀规则
// （老行为保留，避免依赖它部署的实例失效）。
func TestModelFallbackFallsBackToSuffixRule(t *testing.T) {
	p := New("")
	p.SetModelRateOf(func(realm, model string) string {
		if model == "deepseek-v4.1-flash-sg" {
			return "0.03"
		}
		return ""
	})
	p.SetPaidTwinOf(func(realm, model string) string { return "" })
	p.SetModelFallback(true, nil)

	fb, ok := p.ModelFallbackTarget("global", "deepseek-v4.1-flash")
	if !ok || fb != "deepseek-v4.1-flash-sg" {
		t.Fatalf("want -sg suffix fallback, got %q ok=%v", fb, ok)
	}
}

// TestModelFallbackCustomBeatsUpstreamDeclaration 显式配置优先于上游声明
// （运维可以强制改道或禁用）。
func TestModelFallbackCustomBeatsUpstreamDeclaration(t *testing.T) {
	p := New("")
	p.SetPaidTwinOf(func(realm, model string) string {
		if model == "hy3" {
			return "hy3-x"
		}
		return ""
	})
	p.SetModelFallback(true, map[string]string{"cn:hy3": "glm-5.3-flash"})

	fb, ok := p.ModelFallbackTarget("cn", "hy3")
	if !ok || fb != "glm-5.3-flash" {
		t.Fatalf("custom mapping should win, got %q ok=%v", fb, ok)
	}

	// 空串 = 显式禁用该模型的回退。
	p.SetModelFallback(true, map[string]string{"cn:hy3": ""})
	if fb, ok := p.ModelFallbackTarget("cn", "hy3"); ok {
		t.Fatalf("empty custom value must disable fallback, got %q", fb)
	}
}

// TestModelFallbackDisabledIgnoresPaidTwin 开关关闭时恒不回退（即便上游有声明）。
// 与 modelfallback_test.go 的 TestModelFallbackDisabled 并存：那条覆盖内置规则，
// 这条覆盖新增的上游声明来源。
func TestModelFallbackDisabledIgnoresPaidTwin(t *testing.T) {
	p := New("")
	p.SetPaidTwinOf(func(realm, model string) string { return "hy3-x" })
	p.SetModelFallback(false, nil)
	if fb, ok := p.ModelFallbackTarget("cn", "hy3"); ok {
		t.Fatalf("disabled switch must not fall back, got %q", fb)
	}
}
