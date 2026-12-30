package pool

import (
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// revoked 是「等重新登录」的持久态：until 到期也不得被普通选号/兜底捞回。
// 这是「每次重登后约 1 天又变需重新登录 1时59分」循环的根因：旧实现 until 到期后
// healthy() 放行 → 普通 chat 401 → 用已废 RT 再刷 → 再 park 2h → 永续。
func TestAuthRevokedSurvivesUntilExpiry(t *testing.T) {
	p := New("")
	p.SetRandomSource(func(int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "u1"})
	p.SetCredits("u1", 1000, 0)
	p.CooldownAuthRevoked("u1", time.Millisecond)
	time.Sleep(5 * time.Millisecond)

	// until 已过：仍是 revoked → 不可选。
	if got := p.Pick(); got != nil {
		t.Fatalf("revoked account must stay out of selection after until: got %q", got.UID)
	}
	st, _ := p.Status("u1")
	if !st.Cooling || !st.AuthRevoked {
		t.Fatalf("revoked must remain Cooling+AuthRevoked after until: %+v", st)
	}

	// 到点（until 已过）→ RevokedCandidates 返回，供专用探针复验。
	if got := p.RevokedCandidates(time.Now()); len(got) != 1 || got[0] != "u1" {
		t.Fatalf("RevokedCandidates = %v, want [u1]", got)
	}

	// 探针失败推后一个窗口后，候选消失。
	p.TouchRevoked("u1", time.Hour)
	if got := p.RevokedCandidates(time.Now()); len(got) != 0 {
		t.Fatalf("after TouchRevoked want no candidates, got %v", got)
	}

	// 重新登录（Revive）才恢复选号。
	p.Revive("u1")
	if got := p.Pick(); got == nil || got.UID != "u1" {
		t.Fatalf("after Revive want u1 selectable, got %+v", got)
	}
}
