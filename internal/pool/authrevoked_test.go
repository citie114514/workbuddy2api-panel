package pool

import (
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// 撤销处置必须幂等且有界：重复命中不能升级成 disabled，也不能把冷却越叠越长
// （每次都是 now+2h，而不是退避倍增），这样用户重新登录后一轮之内账号就会回池。
func TestCooldownAuthRevokedNeverDisables(t *testing.T) {
	p := New("")
	p.SetRandomSource(func(int64) int64 { return 0 })
	p.Add(&auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	p.SetCredits("u1", 1000, 0)

	for i := 0; i < 5; i++ {
		if !p.CooldownAuthRevoked("u1", 0) {
			t.Fatalf("call %d: CooldownAuthRevoked returned false", i)
		}
		st, ok := p.Status("u1")
		if !ok {
			t.Fatal("account vanished")
		}
		if st.Disabled {
			t.Fatalf("call %d: revoked account must never be disabled: %+v", i, st)
		}
		if !st.Cooling {
			t.Fatalf("call %d: revoked account must be cooled: %+v", i, st)
		}
		if st.Reason != AuthRevokedReason {
			t.Fatalf("call %d: reason = %q, want %q", i, st.Reason, AuthRevokedReason)
		}
		if d := time.Until(st.Until); d <= 0 || d > defaultAuthRevokedCooldown+time.Minute {
			t.Fatalf("call %d: cooldown = %v, want about %v", i, d, defaultAuthRevokedCooldown)
		}
	}
}

func TestCooldownAuthRevokedUnknownUID(t *testing.T) {
	p := New("")
	if p.CooldownAuthRevoked("nope", 0) {
		t.Fatal("unknown uid must not report success")
	}
}
