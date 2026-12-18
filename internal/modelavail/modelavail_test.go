package modelavail

import (
	"testing"
	"time"
)

func newTestReg() *Registry {
	return New(time.Hour, time.Hour, 2)
}

func TestModelMissingMarksImmediately(t *testing.T) {
	r := newTestReg()
	r.ObserveModelMissing("cn", "hy3", "11102 model [hy3] service info not found")
	v := r.Verdict("cn", "hy3")
	if !v.Known || v.Status != StatusModelMissing || v.Available() {
		t.Fatalf("want known model_missing unavailable, got %+v", v)
	}
	if v.Reason == "" {
		t.Fatal("want reason recorded")
	}
}

func TestPlanDeniedNeedsMultipleAccounts(t *testing.T) {
	r := newTestReg()
	if r.ObservePlanDenied("global", "gpt-6-sol", "a1", "11158 not allowed for user type") {
		t.Fatal("single account must not mark plan-denied")
	}
	if !r.ObservePlanDenied("global", "gpt-6-sol", "a2", "11158 not allowed for user type") {
		t.Fatal("second distinct account must upgrade to plan-denied")
	}
	v := r.Verdict("global", "gpt-6-sol")
	if v.Status != StatusPlanDenied || v.Available() {
		t.Fatalf("want known plan_denied unavailable, got %+v", v)
	}
	// 同一账号重复命中不去重计数：再命中 a2 不应把计数抬到 3。
	r.ObservePlanDenied("global", "gpt-6-sol", "a2", "x")
	if e := r.Entries(); len(e) == 1 && e[0].Accounts != 2 {
		t.Fatalf("duplicate account should not raise count, got %d", e[0].Accounts)
	}
}

func TestObserveOKClearsDenied(t *testing.T) {
	r := newTestReg()
	r.ObservePlanDenied("global", "gpt-6-sol", "a1", "x")
	r.ObservePlanDenied("global", "gpt-6-sol", "a2", "x")
	if v := r.Verdict("global", "gpt-6-sol"); v.Available() {
		t.Fatal("precondition: should be denied")
	}
	r.ObserveOK("global", "gpt-6-sol")
	if v := r.Verdict("global", "gpt-6-sol"); v.Status != StatusOK || !v.Available() {
		t.Fatalf("ObserveOK should clear verdict, got %+v", v)
	}
}

func TestVerdictExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := newTestReg()
	r.now = func() time.Time { return now }
	r.ObserveModelMissing("cn", "hy3", "11102")
	if v := r.Verdict("cn", "hy3"); !v.Known || v.Available() {
		t.Fatal("precondition: should be known unavailable")
	}
	now = now.Add(2 * time.Hour)
	if v := r.Verdict("cn", "hy3"); v.Known {
		t.Fatalf("expired verdict must not be known, got %+v", v)
	}
}

func TestUnknownVerdictIsAvailable(t *testing.T) {
	r := newTestReg()
	v := r.Verdict("cn", "hy3")
	if v.Known {
		t.Fatal("no entry should be Unknown")
	}
	if !v.Available() {
		t.Fatal("Unknown must be treated as available")
	}
}

func TestMarkProbe(t *testing.T) {
	r := newTestReg()
	r.MarkProbe("global", "gpt-6-sol", StatusOK, "", time.Now().Add(time.Hour))
	if v := r.Verdict("global", "gpt-6-sol"); v.Status != StatusOK || !v.Available() {
		t.Fatalf("want ok, got %+v", v)
	}
}

// TestConfigureDisablesLedger 总开关关闭：观测不落账、查询恒未知、条目清空不可见；
// 重新打开后旧条目（TTL 内）恢复——配置热改不丢已观测事实。
func TestConfigureDisablesLedger(t *testing.T) {
	r := newTestReg()
	r.ObserveModelMissing("cn", "hy3", "11102")
	if v := r.Verdict("cn", "hy3"); v.Available() {
		t.Fatal("precondition: should be unavailable")
	}
	r.Configure(false, true, time.Hour, time.Hour, 2)
	if r.Enabled() {
		t.Fatal("Enabled should be false after Configure")
	}
	if v := r.Verdict("cn", "hy3"); v.Known {
		t.Fatalf("disabled ledger must report unknown, got %+v", v)
	}
	r.ObserveModelMissing("cn", "glm-5.3", "11102")
	if len(r.Entries()) != 0 {
		t.Fatal("disabled ledger must return no entries")
	}
	// 重新打开：旧条目恢复（未被清空），关闭期间新观测不生效。
	r.Configure(true, true, time.Hour, time.Hour, 2)
	if v := r.Verdict("cn", "hy3"); v.Known && v.Available() {
		t.Fatalf("old entry should reappear after enable, got %+v", v)
	}
	if v := r.Verdict("cn", "glm-5.3"); v.Known {
		t.Fatalf("observation made while disabled must not be recorded, got %+v", v)
	}
}

// TestConfigureProbeEnabled 主动探活开关独立于总开关。
func TestConfigureProbeEnabled(t *testing.T) {
	r := newTestReg()
	r.Configure(true, false, time.Hour, time.Hour, 2)
	if !r.Enabled() || r.ProbeEnabled() {
		t.Fatalf("enabled=%v probeEnabled=%v, want true/false", r.Enabled(), r.ProbeEnabled())
	}
}
