package upstream

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

type modelTier struct {
	Enabled    *bool    `json:"enabled"`
	AccessMode string   `json:"accessMode"`
	Required   string   `json:"requiredUserType"`
	Models     []string `json:"modelIds"`
}

// 仅 paywall 是硬门槛。订阅优先也带 requiredUserType，但免费用户可用。
func (c *Client) storeTiers(realm string, tiers []modelTier, primary bool) {
	if tiers == nil {
		return
	}
	rules := map[string]string{}
	for _, t := range tiers {
		if (t.Enabled != nil && !*t.Enabled) || t.AccessMode != "paywall" {
			continue
		}
		required := strings.ToLower(strings.TrimSpace(t.Required))
		if required == "" {
			required = "unknown"
		}
		for _, id := range t.Models {
			rules[id] = required
		}
	}
	if primary {
		c.paywalls.Store(realm, rules)
	} else if len(rules) > 0 {
		// 桌面端未返回分级时，保留其他目录提供的硬门槛。
		c.paywalls.LoadOrStore(realm, rules)
	}
}

func (c *Client) RequiredPlan(realm, model string) string {
	if rules, ok := c.paywalls.Load(realm); ok {
		return rules.(map[string]string)[model]
	}
	return ""
}

type planCache struct {
	fetch   sync.Mutex
	current atomic.Pointer[accountPlan]
}
type accountPlan struct {
	name  string
	until time.Time
}

func (c *Client) planFor(uid string) *planCache {
	if v, ok := c.plans.Load(uid); ok {
		return v.(*planCache)
	}
	v, _ := c.plans.LoadOrStore(uid, &planCache{})
	return v.(*planCache)
}

// 只认有效的订阅包。奖励包、剩余积分和免费试用不能证明付费权限。
func (c *Client) rememberPlan(uid string, packs []CreditPackage) {
	now := time.Now()
	plan := accountPlan{until: now.Add(10 * time.Minute)}
	for _, pkg := range packs {
		if pkg.ExpiresAt > 0 && pkg.ExpiresAt <= now.UnixMilli() {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(pkg.Name)) {
		case "free plan subscription", "buddy ai个人体验版":
			if plan.name == "" {
				plan.name = "free"
			}
		case "pro plan subscription", "pro subscription", "standard plan subscription", "buddy ai个人专业版":
			plan.name = "standard"
			if pkg.ExpiresAt > 0 && pkg.ExpiresAt < plan.until.UnixMilli() {
				plan.until = time.UnixMilli(pkg.ExpiresAt)
			}
		}
	}
	c.planFor(uid).current.Store(&plan)
}

func (c *Client) HasPaywall(realm string) bool {
	rules, ok := c.paywalls.Load(realm)
	return ok && len(rules.(map[string]string)) > 0
}

// WarmPlan 复用定期余额查询。冷启动按账号合并并发查询，不为每个模型发请求。
func (c *Client) WarmPlan(a *auth.Auth) {
	if a == nil || a.IsEnterprise() {
		return
	}
	if !c.HasPaywall(a.Realm()) {
		return
	}
	slot := c.planFor(a.UID)
	slot.fetch.Lock()
	defer slot.fetch.Unlock()
	old := slot.current.Load()
	if old != nil && time.Now().Before(old.until) {
		return
	}
	if _, _, _, err := c.CreditPackages(a); err != nil {
		slot.current.CompareAndSwap(old, &accountPlan{until: time.Now().Add(time.Minute)})
	}
}

// PlanKnown 区分已有明确套餐与上游未返回可识别订阅。
func (c *Client) PlanKnown(uid string) bool {
	plan := c.planFor(uid).current.Load()
	return plan != nil && plan.name != "" && time.Now().Before(plan.until)
}

// PlanAllows 在选号锁内调用，只读内存，不请求上游。
func (c *Client) PlanAllows(uid, realm, model string) bool {
	need := c.RequiredPlan(realm, model)
	if need == "" {
		return true
	}
	plan := c.planFor(uid).current.Load()
	if plan == nil || !time.Now().Before(plan.until) {
		return false
	}
	return (need == "standard" || need == "pro") && plan.name == "standard"
}
