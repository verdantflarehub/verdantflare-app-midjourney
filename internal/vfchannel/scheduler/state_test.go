package scheduler

import (
	"testing"
	"time"
)

func TestPauseLayers(t *testing.T) {
	p, e := ParsePause(`{"holds":{"human_operating":{},"manual":{}},"blocks":{"browser_unavailable":{},"rate_limited":{}}}`)
	if e != nil {
		t.Fatal(e)
	}
	p.Clear("browser_unavailable", false)
	p.Clear("manual", true)
	if p.Reason() != "human_operating" {
		t.Fatal(p.Reason())
	}
	p.Clear("human_operating", true)
	if p.Reason() != "rate_limited" {
		t.Fatal(p.Reason())
	}
	p.Expire(time.Now())
	if p.Reason() != "rate_limited" {
		t.Fatal("unbounded block expired")
	}
}
func TestThrottle(t *testing.T) {
	now := time.Now()
	a := Throttle{Last: now}
	b := Throttle{Last: now}
	if a.Next(1).Sub(now) != 12*time.Second {
		t.Fatal("gap below 12")
	}
	for i := 0; i < 20; i++ {
		a.Result(429)
	}
	if a.Penalty != 300 || b.Penalty != 0 {
		t.Fatal("penalty isolation")
	}
	a.Result(200)
	if a.Penalty != 150 || a.Consecutive != 0 {
		t.Fatal(a)
	}
	a.Grace = now.Add(time.Hour)
	if !a.Next(12).Equal(a.Grace) {
		t.Fatal("grace ignored")
	}
}
func TestBudgetMatrix(t *testing.T) {
	cases := []struct{ limit, unit, estimate, upper, want string }{{"0", "gpu_minutes", "0", "", "quota_exhausted"}, {"", "", "0", "", ""}, {"", "", "", "", "cost_unknown"}, {"2", "gpu_minutes", "1", "", ""}, {"1", "gpu_minutes", "2", "", "quota_exhausted"}, {"2", "gpu_minutes", "", "1", ""}, {"1", "gpu_minutes", "", "2", "quota_exhausted"}, {"2", "gpu_minutes", "", "", "cost_unknown"}, {"2", "usd", "1", "", "invalid_field"}, {"2", "", "1", "", "invalid_field"}, {"-1", "gpu_minutes", "0", "", "invalid_field"}}
	for _, c := range cases {
		_, e := Budget(c.limit, c.unit, c.estimate, c.upper)
		got := ""
		if e != nil {
			got = e.Error()
		}
		if got != c.want {
			t.Fatalf("%+v got %s", c, got)
		}
	}
}
