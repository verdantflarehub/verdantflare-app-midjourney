package store

import (
	"bytes"
	"encoding/json"
	"fmt"
)

type Policy struct {
	Gap         int    `json:"min_submit_gap_seconds"`
	Inflight    int    `json:"max_inflight_jobs"`
	Daily       int    `json:"daily_submit_limit"`
	AllowTurbo  bool   `json:"allow_turbo"`
	Speed       string `json:"default_speed"`
	Threshold   int    `json:"rate_limit_pause_threshold"`
	Cooldown    int    `json:"cooldown_minutes"`
	Grace       int    `json:"post_takeover_grace_seconds"`
	LegacyGrace *int   `json:"resume_grace_seconds,omitempty"`
	Unknown     string `json:"on_submission_unknown"`
}

func ParsePolicy(raw json.RawMessage) (Policy, error) {
	p := Policy{Speed: "relax", Threshold: 3, Grace: 60, Unknown: "pause"}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, fmt.Errorf("INVALID_FIELD")
	}
	if p.LegacyGrace != nil {
		var keys map[string]any
		_ = json.Unmarshal(raw, &keys)
		if _, ok := keys["post_takeover_grace_seconds"]; !ok {
			p.Grace = *p.LegacyGrace
		}
	}
	if p.Gap < 12 || p.Inflight < 1 || p.Daily < 0 || p.Threshold < 1 || p.Cooldown < 0 || p.Grace < 0 || (p.Speed != "relax" && p.Speed != "fast" && p.Speed != "turbo") || (p.Unknown != "pause" && p.Unknown != "hold") {
		return p, fmt.Errorf("INVALID_FIELD")
	}
	return p, nil
}
