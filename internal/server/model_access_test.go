package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func TestModelListSubscriptions(t *testing.T) {
	reset := func() {
		dynamicModelsCache.Lock()
		dynamicModelsCache.ids = nil
		dynamicModelsCache.fetched = time.Time{}
		dynamicModelsCache.lastFail = time.Time{}
		dynamicModelsCache.Unlock()
	}
	reset()
	defer reset()
	const catalog = `{"code":0,"data":{"models":[{"id":"priority"},{"id":"exclusive"},{"id":"cooled"}],"modelTiers":[{"accessMode":"paywall","requiredUserType":"standard","modelIds":["exclusive"]},{"requiredUserType":"standard","modelIds":["priority"]},{"enabled":false,"accessMode":"paywall","modelIds":["priority"]}]}}`
	plan := "Free Plan Subscription"
	c := &upstream.Client{ChatBaseCN: "https://fake.example", BillingBaseCN: "https://fake.example", HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := catalog
		if strings.Contains(r.URL.Path, "get-user-resource") {
			body = `{"code":0,"data":{"Response":{"Data":{"Accounts":[{"PackageName":"` + plan + `","DeductionEndTime":4102444800000},{"PackageName":"Bonus Pack"}]}}}}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	a := &auth.Auth{UID: "free", AccessToken: "a", ExpiresAt: 9999999999}
	p := testPoolWith(a)
	p.BlockModelBackoff(a.UID, "cooled", "11158 not allowed")
	h := NewHandler(Config{Pool: p, Upstream: c})
	check := func(want bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/models", nil))
		b := rec.Body.String()
		if !strings.Contains(b, "cn:priority") || strings.Contains(b, "cn:exclusive") != want || strings.Contains(b, "cn:cooled") {
			t.Fatalf("paid=%v models=%s", want, b)
		}
	}
	check(false)
	plan = "Pro Plan Subscription"
	if _, _, _, err := c.CreditPackages(a); err != nil {
		t.Fatal(err)
	}
	check(true)
	free := &auth.Auth{UID: "other", AccessToken: "b", ExpiresAt: 9999999999}
	p.Add(free)
	p.SetCredits("other", 1000, 0)
	plan = "Free Plan Subscription"
	if _, _, _, err := c.CreditPackages(free); err != nil {
		t.Fatal(err)
	}
	if got := p.PickExcludingForRealm(nil, "exclusive", "cn"); got != a {
		t.Fatal("must route to subscriber")
	}
	if p.StickyEligibleForModelRealm("other", "exclusive", "cn") {
		t.Fatal("free account retained sticky binding")
	}
	p.Disable("other", "test")
	plan = "Bonus Pack"
	if _, _, _, err := c.CreditPackages(a); err != nil {
		t.Fatal(err)
	}
	check(false)
}
