package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func gatewayVerifyClient(status int, body string) *upstream.Client {
	return &upstream.Client{
		ChatBaseCN: "https://fake.example",
		HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: status,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		})},
	}
}

func applyGateway401(h *Handler, uid string) {
	const body = "<html>401 Authorization Required</html>"
	h.applyErrorPolicy(uid, upstream.ErrSessionDead, body, "glm-5.2", &upstream.Error{
		Kind: upstream.ErrSessionDead, Status: http.StatusUnauthorized, Msg: body,
	})
}

func TestGateway401AliveSavesTokensAndClearsDeadCount(t *testing.T) {
	fp := filepath.Join(t.TempDir(), "workbuddy.json")
	a := &auth.Auth{UID: "u1", AccessToken: "old-at", RefreshToken: "old-rt", FilePath: fp, ExpiresAt: 9999999999}
	p := testPoolWith(a)
	p.NoteSessionDead("u1")
	p.NoteSessionDead("u1")
	h := NewHandler(Config{Pool: p, Upstream: gatewayVerifyClient(200,
		`{"code":0,"data":{"accessToken":"new-at","refreshToken":"new-rt","expiresIn":7200}}`)})
	applyGateway401(h, "u1")

	raw, err := os.ReadFile(fp)
	if err != nil {
		t.Fatalf("read saved auth: %v", err)
	}
	saved, err := auth.Parse(raw)
	if err != nil {
		t.Fatalf("parse saved auth: %v", err)
	}
	if saved.AccessToken != "new-at" || saved.RefreshToken != "new-rt" {
		t.Fatalf("saved tokens = %q/%q", saved.AccessToken, saved.RefreshToken)
	}
	if p.NoteSessionDead("u1") || p.NoteSessionDead("u1") {
		t.Fatal("refresh alive must clear the previous consecutive-dead count")
	}
	if st, _ := p.Status("u1"); st.Disabled {
		t.Fatalf("alive account must not be disabled: %+v", st)
	}
}

func TestGateway401AliveSaveFailureDoesNotDisable(t *testing.T) {
	a := &auth.Auth{UID: "u1", AccessToken: "old-at", RefreshToken: "old-rt", ExpiresAt: 9999999999}
	p := testPoolWith(a)
	h := NewHandler(Config{Pool: p, Upstream: gatewayVerifyClient(200,
		`{"code":0,"data":{"accessToken":"new-at","refreshToken":"new-rt"}}`)})
	applyGateway401(h, "u1")
	if st, _ := p.Status("u1"); st.Disabled {
		t.Fatalf("successful refresh with save failure must not disable: %+v", st)
	}
}

// 上游撤销会话族（invalid_grant: refresh token revoked）时：账号必须停在「冷却+原因」，
// 绝不能写成 disabled。disabled 是终态，选号跳过、keepalive 也跳过，账号从此没有自愈
// 路径——这正是误报后「一直已禁用」的成因。
func TestGateway401RevokedParksWithoutDisabling(t *testing.T) {
	const revoked = `{"code":12153,"msg":"12153:refresh token failed:idsvc token: invalid_grant: refresh token revoked (http 401)"}`
	a := &auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999}
	p := testPoolWith(a)
	h := NewHandler(Config{Pool: p, Upstream: gatewayVerifyClient(http.StatusUnauthorized, revoked)})

	for i := 0; i < pool.SessionDeadThreshold()*2; i++ {
		if got := h.recoverGateway401("u1"); got != upstream.VerifyRevoked {
			t.Fatalf("call %d: verdict = %v, want VerifyRevoked", i, got)
		}
		st, ok := p.Status("u1")
		if !ok {
			t.Fatal("account vanished")
		}
		if st.Disabled {
			t.Fatalf("call %d: revoked account must not be disabled: %+v", i, st)
		}
		if !st.Cooling || st.Reason != pool.AuthRevokedReason {
			t.Fatalf("call %d: revoked account must be parked with a clear reason: %+v", i, st)
		}
	}
}

func TestGateway401InconclusiveDoesNotAccumulateDead(t *testing.T) {
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: gatewayVerifyClient(503, "temporarily unavailable")})
	for i := 0; i < 4; i++ {
		applyGateway401(h, "u1")
	}
	st, _ := p.Status("u1")
	if st.Disabled || !st.Cooling {
		t.Fatalf("inconclusive result should only soft-cool, got %+v", st)
	}
}

func TestGateway401DeadDisablesAtThird(t *testing.T) {
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at", RefreshToken: "rt", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: gatewayVerifyClient(400, `{"code":12153,"msg":"refresh token invalid"}`)})
	for i := 0; i < 2; i++ {
		applyGateway401(h, "u1")
		if st, _ := p.Status("u1"); st.Disabled {
			t.Fatalf("dead result %d must not disable yet", i+1)
		}
	}
	applyGateway401(h, "u1")
	st, _ := p.Status("u1")
	if !st.Disabled || st.DisabledReason != "gateway 401 refresh rejected" {
		t.Fatalf("third explicit rejection must disable: %+v", st)
	}
}

func TestGateway401ChatRecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refresh int
		retry   int
		chats   int
	}{
		{"recovered", 200, 200, 2}, {"still unauthorized", 200, 401, 2}, {"rejected", 400, 0, 1}, {"unavailable", 503, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &auth.Auth{UID: "u1", AccessToken: "old-at", RefreshToken: "rt", ExpiresAt: 9999999999, FilePath: filepath.Join(t.TempDir(), "auth.json")}
			p := testPoolWith(a)
			c := gatewayVerifyClient(200, "")
			chats, refreshes := 0, 0
			c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				status, body := 401, "<html>401 Authorization Required</html>"
				if strings.HasSuffix(r.URL.Path, "/token/refresh") {
					refreshes++
					status, body = tc.refresh, `{"code":12153,"msg":"refresh token invalid"}`
					if status == 200 {
						body = `{"code":0,"data":{"accessToken":"new-at","refreshToken":"new-rt","expiresIn":7200}}`
					}
				} else {
					chats++
					if chats == 2 && r.Header.Get("Authorization") == "Bearer new-at" && tc.retry == 200 {
						status, body = 200, sseOK
					}
				}
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			h := NewHandler(Config{Pool: p, Upstream: c, MaxRotate: 1})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.2","messages":[]}`)))
			if chats != tc.chats || refreshes != 1 || (rec.Code == 200) != (tc.retry == 200) || strings.Contains(rec.Body.String(), "Authorization Required") {
				t.Fatalf("chats=%d refreshes=%d status=%d body=%s", chats, refreshes, rec.Code, rec.Body)
			}
		})
	}
}
