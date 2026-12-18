// Package modelavail 记录「某 (域, 模型) 当前能不能用」的判定结果。
//
// 背景：WorkBuddy 客户端上的 free 计划不再提供部分国际模型（gpt / grok 等），
// 但上游的模型目录（含 /v3/config）仍会把它们列出来，字段上看不出差异。只有真正
// 发请求被拒才知道：
//   - 11102「model [X] service info not found」= 该域没有这个模型（已下架 / 不在架）；
//   - 11158「not allowed for user type」= 账号套餐无权使用该模型（免费计划无权）。
//
// 这两个都是**模型级**信号：换号对前者完全无用，对后者只有换到有权限的账号才有效。
// 网关若每个请求都重新去撞一遍，客户端看到的就是「反复报错」，而官方客户端此时
// 会直接把它标成不可用。
//
// 本包做的事：把观测到的模型级拒绝汇总成「可用性台账」，
//   - 标记：/v1/models 的条目附加 available / unavailable_reason（**只增字段**，
//     既有字段与结构一字不动，对外返回结构保持稳定）；
//   - 跳过：chat 入口对已判定不可用的 (域, 模型) 不再打上游，直接按既有
//     model_unavailable 错误口径返回，省掉一次必然失败的轮转；
//   - 降级：模型级配额阻塞的换等价型号仍走 pool.ModelFallbackTarget（那是
//     「这个模型被限流」而不是「这个模型不可用」，语义不同，两条线互不干扰）。
//
// 判定来源有两类，均以「观测」为准，不做无依据的猜测：
//  1. 被动观测：从真实请求的上游错误里学习（ErrModelMissing=11102、
//     ErrModelBlocked=11158）；11158 需**多个不同账号**都命中才升级为池级不可用
//     （单个号的 11158 可能是账号类型差异，换号就能成功）；
//  2. 主动探测：Probe(...) 用上游的零成本探活请求形状（见 protocol）主动确认，
//     结果写入同一台账。默认不启用（会真实出站），供运维按需调用。
package modelavail

import (
	"sync"
	"time"
)

// Status 是某个 (域, 模型) 的可用性结论。
type Status string

const (
	// StatusUnknown 没有观测到，按可用处理（不因为没数据就拦请求）。
	StatusUnknown Status = "unknown"
	// StatusOK 观测到可正常服务。
	StatusOK Status = "ok"
	// StatusModelMissing 11102：该域没有这个模型 id（已下架 / 不在架）。
	StatusModelMissing Status = "model_missing"
	// StatusPlanDenied 11158：账号套餐无权使用该模型（免费计划无权）。
	StatusPlanDenied Status = "plan_denied"
)

// Entry 一个 (域, 模型) 的可用性判定。
type Entry struct {
	Realm    string    `json:"realm"`
	Model    string    `json:"model"`
	Status   Status    `json:"status"`
	Reason   string    `json:"reason,omitempty"`
	Until    time.Time `json:"until,omitempty"`
	SeenAt   time.Time `json:"seen_at"`
	Accounts int       `json:"accounts,omitempty"`
	// accounts 11158 的去重账号集（不对外序列化，只在台账内部记账）。
	accounts map[string]struct{}
}

// Verdict 是一次查询的最终结论。
type Verdict struct {
	Status Status
	Reason string
	Until  time.Time
	Known  bool // false = 台账里没有条目，按可用处理
}

// Available 报告该 (域, 模型) 当前是否可以服务。
func (v Verdict) Available() bool {
	return !v.Known || v.Status == StatusOK || v.Status == StatusUnknown
}

// Registry 并发安全的可用性台账。
type Registry struct {
	mu    sync.RWMutex
	byKey map[string]*Entry
	// enabled 总开关（models.availability.enabled，默认 true）：关闭后所有观测/查询
	// 都是空操作——/v1/models 不再追加可用性字段、chat 不再跳过、/model_probe 拒绝。
	// 已有台账保留在内存但不生效（重新打开即刻恢复，直到条目 TTL 过期）。
	enabled bool
	// probeEnabled 主动探活端点开关（models.availability.probe_enabled，默认 true）：
	// 关闭只影响 POST /model_probe，被动观测不受影响。
	probeEnabled bool
	// missingTTL 11102 条目的有效期：模型下架是稳定的，但也可能被上游重新上架，
	// 给一个较长但非永久的窗口，到期复验（默认 24h）。
	missingTTL time.Duration
	// deniedTTL 11158 条目的有效期：套餐无权通常稳定，但免费计划可能解锁，
	// 到期复验（默认 6h）。
	deniedTTL time.Duration
	// planDeniedThreshold 多少个不同账号都命中 11158 才升级为池级「套餐无权」。
	// 1 个号的 11158 可能是该号自身套餐差异，不据此跳过全部账号。
	planDeniedThreshold int
	now                 func() time.Time
}

// New 新建台账。非正值回落默认值。
func New(missingTTL, deniedTTL time.Duration, planDeniedThreshold int) *Registry {
	if missingTTL <= 0 {
		missingTTL = 24 * time.Hour
	}
	if deniedTTL <= 0 {
		deniedTTL = 6 * time.Hour
	}
	if planDeniedThreshold <= 0 {
		planDeniedThreshold = 2
	}
	return &Registry{
		byKey:               map[string]*Entry{},
		enabled:             true,
		probeEnabled:        true,
		missingTTL:          missingTTL,
		deniedTTL:           deniedTTL,
		planDeniedThreshold: planDeniedThreshold,
		now:                 time.Now,
	}
}

// Configure 热更新台账策略（main 启动装配与面板保存配置时调用）。
//
// 非正时长/阈值回落内置默认；enabled/probeEnabled 由配置显式给出（默认 true）。
// 与其它 pool 热参同风格：只改策略，不清空已观测到的条目——关闭再打开能立刻恢复。
func (r *Registry) Configure(enabled, probeEnabled bool, missingTTL, deniedTTL time.Duration, planDeniedThreshold int) {
	if r == nil {
		return
	}
	if missingTTL <= 0 {
		missingTTL = 24 * time.Hour
	}
	if deniedTTL <= 0 {
		deniedTTL = 6 * time.Hour
	}
	if planDeniedThreshold <= 0 {
		planDeniedThreshold = 2
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabled = enabled
	r.probeEnabled = probeEnabled
	r.missingTTL = missingTTL
	r.deniedTTL = deniedTTL
	r.planDeniedThreshold = planDeniedThreshold
}

// Enabled 报告可用性台账总开关当前状态。
func (r *Registry) Enabled() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.enabled
}

// ProbeEnabled 报告主动探活端点开关当前状态。
func (r *Registry) ProbeEnabled() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.probeEnabled
}

func key(realm, model string) string { return realm + "\x1f" + model }

// ObserveModelMissing 记录 11102：该域没有这个模型 id。
// 单账号命中即成立——11102 是模型 id 层面的确定性答复，换号一字不差。
func (r *Registry) ObserveModelMissing(realm, model, reason string) {
	if r == nil || realm == "" || model == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return
	}
	now := r.now()
	e := r.getLocked(realm, model, now)
	e.Status = StatusModelMissing
	e.Reason = reason
	e.Until = now.Add(r.missingTTL)
	e.SeenAt = now
	e.Accounts = 1
}

// ObservePlanDenied 记录 11158（账号套餐无权）。按账号去重计数，达到阈值才升级为
// 池级不可用；未达阈值只保留计数，不改变结论。返回本次是否已升级为不可用。
func (r *Registry) ObservePlanDenied(realm, model, uid, reason string) bool {
	if r == nil || realm == "" || model == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return false
	}
	now := r.now()
	e := r.getLocked(realm, model, now)
	// 首次命中：先落账为 plan_denied（尚未达阈值，Verdict 仍按「未升级」处理——
	// 调用方通过返回值判断是否已升级；但条目本身要记下，避免下次计数被丢弃）。
	if e.Status != StatusPlanDenied {
		e.Status = StatusPlanDenied
		e.Reason = reason
		e.SeenAt = now
		e.Until = now.Add(r.deniedTTL)
	}
	if uid != "" {
		if e.accounts == nil {
			e.accounts = map[string]struct{}{}
		}
		e.accounts[uid] = struct{}{}
		e.Accounts = len(e.accounts)
	}
	return e.Accounts >= r.planDeniedThreshold
}

// ObserveOK 记录该 (域, 模型) 确实可用：清掉旧结论与计数（账号级负缓存恢复后
// 台账必须跟着恢复，否则一次误判会把模型永久标死）。
func (r *Registry) ObserveOK(realm, model string) {
	if r == nil || realm == "" || model == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return
	}
	now := r.now()
	e := r.getLocked(realm, model, now)
	e.Status = StatusOK
	e.Reason = ""
	// OK 也带有效期：等台账被下一次真实观测刷新，避免「一次成功」永久掩盖
	// 后续的不可用信号。
	e.Until = now.Add(r.missingTTL)
	e.SeenAt = now
	e.Accounts = 0
	e.accounts = nil
}

// Verdict 查询结论。过期条目视为未知（复验），不沿用旧判定。
func (r *Registry) Verdict(realm, model string) Verdict {
	if r == nil || realm == "" || model == "" {
		return Verdict{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.enabled {
		return Verdict{}
	}
	now := r.now()
	e, ok := r.byKey[key(realm, model)]
	if !ok || now.After(e.Until) {
		return Verdict{}
	}
	// 11158 尚未达到多账号阈值时，只是「观测到过」，不能据此判不可用（换号可能成功），
	// 当作未知处理，避免把套餐无权信号在证据不足时提前落地。
	if e.Status == StatusPlanDenied && e.Accounts < r.planDeniedThreshold {
		return Verdict{}
	}
	return Verdict{Status: e.Status, Reason: e.Reason, Until: e.Until, Known: true}
}

// MarkProbe 写入主动探测的结果（供运维显式触发的探活使用）。
func (r *Registry) MarkProbe(realm, model string, status Status, reason string, until time.Time) {
	if r == nil || realm == "" || model == "" || until.IsZero() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.enabled {
		return
	}
	now := r.now()
	e := r.getLocked(realm, model, now)
	e.Status = status
	e.Reason = reason
	e.Until = until
	e.SeenAt = now
}

// Entries 返回当前台账快照（未过期条目）。
func (r *Registry) Entries() []Entry {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if !r.enabled {
		return nil
	}
	now := r.now()
	out := make([]Entry, 0, len(r.byKey))
	for _, e := range r.byKey {
		if now.After(e.Until) {
			continue
		}
		out = append(out, *e)
	}
	return out
}

func (r *Registry) getLocked(realm, model string, now time.Time) *Entry {
	k := key(realm, model)
	e, ok := r.byKey[k]
	if !ok {
		e = &Entry{Realm: realm, Model: model}
		r.byKey[k] = e
	}
	return e
}
