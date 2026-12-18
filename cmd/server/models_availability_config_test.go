package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/livecfg"
	"github.com/linguo2625469/workbuddy2api-panel/internal/modelavail"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
	"github.com/linguo2625469/workbuddy2api-panel/internal/scheduler"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// TestModelsAvailabilityDefaults 键缺席 → 可用性自动探测默认开启，TTL/阈值走推荐值
// （普通老配置不含 models.availability 时行为与此前一致：开启、24h/6h/2 账号）。
func TestModelsAvailabilityDefaults(t *testing.T) {
	c, err := ParseConfig([]byte(`{"listen":":7863"}`))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	a := c.Models.Availability
	if !a.Enabled || !a.ProbeEnabled {
		t.Fatalf("defaults: enabled=%v probe_enabled=%v want true/true", a.Enabled, a.ProbeEnabled)
	}
	if a.MissingTTL != "24h" || a.DeniedTTL != "6h" || a.DeniedAccounts != 2 {
		t.Fatalf("defaults: %+v", a)
	}
	if c.AvailabilityMissingTTL != 24*time.Hour || c.AvailabilityDeniedTTL != 6*time.Hour {
		t.Fatalf("parsed defaults: %v / %v", c.AvailabilityMissingTTL, c.AvailabilityDeniedTTL)
	}
}

// TestModelsAvailabilityCustom 显式自定义：总开关关闭、主动探活关闭、TTL 与阈值覆盖。
func TestModelsAvailabilityCustom(t *testing.T) {
	c, err := ParseConfig([]byte(`{"models":{"availability":{
		"enabled":false,"probe_enabled":false,
		"missing_ttl":"12h","denied_ttl":"3h","denied_accounts":4
	}}}`))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	a := c.Models.Availability
	if a.Enabled || a.ProbeEnabled {
		t.Fatalf("custom switches: enabled=%v probe_enabled=%v want false/false", a.Enabled, a.ProbeEnabled)
	}
	if a.MissingTTL != "12h" || a.DeniedTTL != "3h" || a.DeniedAccounts != 4 {
		t.Fatalf("custom values: %+v", a)
	}
	if c.AvailabilityMissingTTL != 12*time.Hour || c.AvailabilityDeniedTTL != 3*time.Hour {
		t.Fatalf("parsed: %v / %v", c.AvailabilityMissingTTL, c.AvailabilityDeniedTTL)
	}
}

// TestModelsAvailabilityInvalidTTL 时长不可解析或非正 → 启动/保存直接报错（fail fast，
// 不静默回落默认把配置写错藏起来；关停请用 enabled=false）。
func TestModelsAvailabilityInvalidTTL(t *testing.T) {
	cases := []string{
		`{"models":{"availability":{"missing_ttl":"24"}}}`,
		`{"models":{"availability":{"missing_ttl":"-1h"}}}`,
		`{"models":{"availability":{"denied_ttl":"0s"}}}`,
	}
	for _, raw := range cases {
		if _, err := ParseConfig([]byte(raw)); err == nil {
			t.Errorf("ParseConfig(%s) succeeded, want error", raw)
		} else if !strings.Contains(err.Error(), "models.availability") {
			t.Errorf("ParseConfig(%s) err=%v, want models.availability path", raw, err)
		}
	}
}

// TestModelsAvailabilityDeniedAccountsFloor 阈值 <=0 回落默认 2（不视为关闭）。
func TestModelsAvailabilityDeniedAccountsFloor(t *testing.T) {
	c, err := ParseConfig([]byte(`{"models":{"availability":{"denied_accounts":0}}}`))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if c.Models.Availability.DeniedAccounts != 2 {
		t.Fatalf("denied_accounts=%d want fallback 2", c.Models.Availability.DeniedAccounts)
	}
}

// TestSaveConfigAppliesAvailabilityHot 面板保存 → 台账开关/TTL/阈值热生效（无需重启）。
func TestSaveConfigAppliesAvailabilityHot(t *testing.T) {
	fp := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(fp, []byte(`{"models":{"availability":{"enabled":true,"probe_enabled":true,"missing_ttl":"24h","denied_ttl":"6h","denied_accounts":2}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := modelavail.New(24*time.Hour, 6*time.Hour, 2)
	p := pool.New("")
	live := livecfg.New(livecfg.Snapshot{})
	up := upstream.New()
	sch := scheduler.New(scheduler.Config{})

	raw := []byte(`{"models":{"availability":{"enabled":false,"probe_enabled":false,"missing_ttl":"12h","denied_ttl":"3h","denied_accounts":5}}}`)
	if _, err := saveConfig(raw, fp, live, p, up, sch, reg); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	if reg.Enabled() || reg.ProbeEnabled() {
		t.Fatalf("hot switches not applied: enabled=%v probe=%v", reg.Enabled(), reg.ProbeEnabled())
	}

	// 再打开并改短 TTL：观测条目的 Until 应接近 now+30m（而非旧默认 24h）。
	raw = []byte(`{"models":{"availability":{"enabled":true,"probe_enabled":true,"missing_ttl":"30m","denied_ttl":"3h","denied_accounts":1}}}`)
	if _, err := saveConfig(raw, fp, live, p, up, sch, reg); err != nil {
		t.Fatalf("second saveConfig: %v", err)
	}
	if !reg.Enabled() || !reg.ProbeEnabled() {
		t.Fatal("re-enabled switches not applied")
	}
	reg.ObserveModelMissing("cn", "hy3", "11102")
	v := reg.Verdict("cn", "hy3")
	if !v.Known {
		t.Fatal("observation should be recorded after enable")
	}
	if d := time.Until(v.Until); d > 31*time.Minute || d < 29*time.Minute {
		t.Fatalf("missing_ttl not hot-applied: until=%v (in %v)", v.Until, d)
	}
}
