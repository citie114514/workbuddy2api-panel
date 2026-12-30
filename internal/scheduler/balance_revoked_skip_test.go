package scheduler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

// TestBalanceRefreshSkipsAuthRevoked 验证后台余额轮询不再探测「凭据被上游作废」的账号：
// revoked 号不发 UserResource（否则每 ~5min 打一次 401 + 连败计数刷满），
// 只有健康号被轮询；复验唯一交给 session recheck 的 refresh 探针。
func TestBalanceRefreshSkipsAuthRevoked(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"code":0,"data":{"Response":{"Data":{"Accounts":[{"CycleCapacitySize":1000,"CycleCapacityRemain":555,"CycleCapacityUsed":0}]}}}}`))
	}))
	defer srv.Close()

	p := pool.New("")
	p.Add(&auth.Auth{UID: "healthy", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	revoked := &auth.Auth{UID: "revoked", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999}
	p.Add(revoked)
	// 把 revoked 号打成「凭据被上游作废」态：软冷却 + AuthRevokedReason。
	p.CooldownAuthRevoked("revoked", 2*time.Hour)

	up := &upstream.Client{HTTP: srv.Client(), ChatBaseCN: srv.URL, BillingBaseCN: srv.URL}
	s := New(Config{Pool: p, Upstream: up})

	// 后台轮询：健康的选号账号应被查一次，revoked 号应被跳过。
	s.runBalanceRefresh(context.Background(), time.Minute, true)

	if got := hits.Load(); got != 1 {
		t.Fatalf("UserResource 命中次数=%d，期望 1（只有 healthy 被查，revoked 被跳过）", got)
	}

	// 复验仍走 refresh 探针：这里直接确认 revoked 号仍处于排除选号态。
	st, ok := p.Status("revoked")
	if !ok {
		t.Fatalf("revoked 号不在池中")
	}
	if !st.AuthRevoked {
		t.Fatalf("revoked 号应保持 auth_revoked 态，实际 AuthRevoked=%v", st.AuthRevoked)
	}
}
