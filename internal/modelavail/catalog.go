package modelavail

import (
	"sync"

	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// WarmPlans 仅在目录有硬性门槛时查询，网络调用不持池锁。
func WarmPlans(p *pool.Pool, c *upstream.Client, realm string) {
	if p == nil || c == nil || !c.HasPaywall(realm) {
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, uid := range p.AvailableUIDsForRealm(realm) {
		a := p.AuthByUID(uid)
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			c.WarmPlan(a)
		}()
	}
	wg.Wait()
}

// Listable 面板与 Agent 共享同一判定，账号级权限、冷却和积分保底由选号池检查。
func Listable(reg *Registry, p *pool.Pool, realm, model string) bool {
	if reg != nil && !reg.Verdict(realm, model).Available() {
		return false
	}
	if p == nil {
		return false
	}
	if _, blocked := p.ModelHangBlocked(realm, model); blocked {
		return false
	}
	return p.ServableForModelRealm(model, realm) > 0
}
