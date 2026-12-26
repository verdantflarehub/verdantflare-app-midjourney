package scheduler

import (
	"encoding/json"
	"time"
)

type Cause struct {
	Actor  string     `json:"actor,omitempty"`
	Since  time.Time  `json:"since"`
	Until  *time.Time `json:"until,omitempty"`
	CallID string     `json:"call_id,omitempty"`
}
type Pause struct {
	Holds  map[string]Cause `json:"holds"`
	Blocks map[string]Cause `json:"blocks"`
}

var Reasons = []string{"human_operating", "manual", "softban", "cloudflare_challenge", "authorization_required", "submission_unknown", "proxy_unavailable", "browser_unavailable", "rate_limited"}

func ParsePause(b string) (Pause, error) {
	var p Pause
	err := json.Unmarshal([]byte(b), &p)
	if p.Holds == nil {
		p.Holds = map[string]Cause{}
	}
	if p.Blocks == nil {
		p.Blocks = map[string]Cause{}
	}
	return p, err
}
func (p Pause) Reason() string {
	for _, r := range Reasons {
		if _, ok := p.Holds[r]; ok {
			return r
		}
		if _, ok := p.Blocks[r]; ok {
			return r
		}
	}
	if len(p.Holds)+len(p.Blocks) > 0 {
		return "manual"
	}
	return ""
}
func (p *Pause) Expire(now time.Time) {
	for _, r := range []string{"rate_limited", "cloudflare_challenge"} {
		c, ok := p.Blocks[r]
		if ok && c.Until != nil && !now.Before(*c.Until) {
			delete(p.Blocks, r)
		}
	}
}
func (p *Pause) Clear(reason string, hold bool) {
	if hold {
		delete(p.Holds, reason)
	} else {
		delete(p.Blocks, reason)
	}
}

type Throttle struct {
	Last        time.Time `json:"last_submit_at"`
	Penalty     int       `json:"penalty_seconds"`
	Consecutive int       `json:"consecutive_429"`
	Grace       time.Time `json:"grace_until"`
	Day         string    `json:"day"`
	Count       int       `json:"day_count"`
}

func (t Throttle) Next(gap int) time.Time {
	if gap < 12 {
		gap = 12
	}
	next := t.Last.Add(time.Duration(gap+t.Penalty) * time.Second)
	if t.Grace.After(next) {
		next = t.Grace
	}
	return next
}
func (t *Throttle) Result(status int) {
	if status == 429 {
		t.Consecutive++
		t.Penalty += 30
		if t.Penalty > 300 {
			t.Penalty = 300
		}
	} else if status >= 200 && status < 300 {
		t.Penalty /= 2
		t.Consecutive = 0
	}
}
