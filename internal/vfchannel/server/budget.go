package server

import (
	"encoding/json"
	"errors"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"io"
	"net/http"
	"regexp"
)

var minutes = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// Empty means unavailable, including when only a conservative bound is known.
func (s *Service) estimateMinutes(r Request) string {
	if r.Parameters["speed"] == "relax" {
		return "0"
	}
	if s.Estimate != nil {
		value, _ := s.Estimate(r)
		if minutes.MatchString(value) {
			return value
		}
	}
	return ""
}

// One channel job. Image MCP aggregates jobs without sending media or prompts.
func (s *Service) budget(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Model      string `json:"model_id"`
		Capability string `json:"capability_id"`
		Speed      string `json:"speed"`
		Stealth    bool   `json:"stealth"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.Model == "" || input.Capability == "" {
		WriteError(w, failure("invalid_field", 422), false)
		return
	}
	if s.QuoteSupported == nil || !s.QuoteSupported(input.Model, input.Capability) {
		WriteError(w, failure("capability_not_supported", 422), false)
		return
	}
	req := Request{Organization: s.Store.Organization, Model: input.Model, Capability: input.Capability, Parameters: map[string]any{"speed": input.Speed, "stealth": input.Stealth}}
	switch input.Speed {
	case "fast", "turbo", "relax":
	case "":
		req.defaultSpeed = true
		err := s.Store.View(r.Context(), func(tx *store.Tx) error {
			a, err := s.selectAccount(tx, req)
			if err != nil {
				return err
			}
			policy, err := store.ParsePolicy(a.Policy)
			if err == nil {
				req.Parameters["speed"] = policy.Speed
			}
			return err
		})
		var unavailable *Error
		if errors.As(err, &unavailable) && unavailable.Reason == "no_available_account" {
			JSON(w, 200, map[string]any{"unit": "gpu_minutes", "amount": nil, "speed": nil, "reason": "default_speed_unknown"})
			return
		}
		if err != nil {
			WriteError(w, err, false)
			return
		}
	default:
		WriteError(w, failure("invalid_field", 422), false)
		return
	}
	result := map[string]any{"unit": "gpu_minutes", "amount": nil, "speed": req.Parameters["speed"], "reason": nil}
	if amount := s.estimateMinutes(req); amount != "" {
		result["amount"] = amount
	} else {
		result["reason"] = "estimate_unavailable"
	}
	JSON(w, 200, result)
}
