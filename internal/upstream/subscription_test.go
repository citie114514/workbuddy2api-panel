package upstream

import (
	"testing"
	"time"
)

func TestSubscriptionRules(t *testing.T) {
	c := &Client{}
	c.storeTiers("global", []modelTier{{AccessMode: "paywall", Required: "standard", Models: []string{"x"}}}, false)
	if c.PlanAllows("a", "global", "x") || !c.PlanAllows("a", "cn", "x") {
		t.Fatal("unknown plan or wrong realm")
	}
	c.rememberPlan("a", []CreditPackage{{Name: "Pro Plan Subscription", ExpiresAt: time.Now().Add(-time.Hour).UnixMilli()}, {Name: "Free Plan Subscription"}})
	if c.PlanAllows("a", "global", "x") {
		t.Fatal("expired subscription")
	}
	c.storeTiers("global", []modelTier{}, true)
	if !c.PlanAllows("a", "global", "x") {
		t.Fatal("withdrawn paywall")
	}
}
