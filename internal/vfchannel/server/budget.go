package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"slices"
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
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil || r.URL.RawQuery != "" || len(r.Header.Values("X-Caller-Id")) != 1 || len(r.Header.Values("X-Organization-Id")) != 1 || len(r.Header.Values("Authorization")) != 1 {
		quoteError(w, "invalid_argument", "request")
		return
	}
	fields, ok := quoteObject(raw)
	if !ok {
		quoteError(w, "invalid_argument", "request")
		return
	}
	if fields["action"] != nil || fields["operation"] != nil {
		s.inquiry(w, r, fields)
		return
	}
	d := json.NewDecoder(bytes.NewReader(raw))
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
	speed, err := s.resolveQuoteSpeed(r, req)
	if err != nil {
		WriteError(w, err, false)
		return
	}
	if speed == "" {
		JSON(w, 200, map[string]any{"unit": "gpu_minutes", "amount": nil, "speed": nil, "reason": "default_speed_unknown"})
		return
	}
	req.Parameters["speed"] = speed
	result := map[string]any{"unit": "gpu_minutes", "amount": nil, "speed": req.Parameters["speed"], "reason": nil}
	if amount := s.estimateMinutes(req); amount != "" {
		result["amount"] = amount
	} else {
		result["reason"] = "estimate_unavailable"
	}
	JSON(w, 200, result)
}

func (s *Service) resolveQuoteSpeed(r *http.Request, req Request) (string, error) {
	speed, _ := req.Parameters["speed"].(string)
	switch speed {
	case "fast", "turbo", "relax":
		return speed, nil
	case "":
		req.defaultSpeed = true
		err := s.Store.View(r.Context(), func(tx *store.Tx) error {
			a, err := s.selectAccount(tx, req)
			if err != nil {
				return err
			}
			policy, err := store.ParsePolicy(a.Policy)
			if err == nil {
				speed = policy.Speed
			}
			return err
		})
		var unavailable *Error
		if errors.As(err, &unavailable) && unavailable.Reason == "no_available_account" {
			return "", nil
		}
		return speed, err
	default:
		return "", failure("invalid_field", 422)
	}
}

type QuoteModel struct {
	Model      string
	Capability string
	Speeds     []string
}

func quoteObject(raw []byte) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || out[key] != nil {
			return nil, false
		}
		var data json.RawMessage
		if d.Decode(&data) != nil {
			return nil, false
		}
		out[key] = data
	}
	_, err := d.Token()
	return out, err == nil && d.Decode(new(any)) == io.EOF
}

func quoteError(w http.ResponseWriter, code, field string) {
	detail := map[string]string{"code": code}
	if field != "" {
		detail["field"] = field
	}
	JSON(w, 422, map[string]any{"error": detail})
}

func (s *Service) inquiry(w http.ResponseWriter, r *http.Request, f map[string]json.RawMessage) {
	var action, op, model string
	if json.Unmarshal(f["action"], &action) != nil || (action != "list" && action != "quote") {
		quoteError(w, "invalid_argument", "action")
		return
	}
	if json.Unmarshal(f["operation"], &op) != nil || (op != "image.generate" && op != "image.edit" && op != "image.inpaint") {
		quoteError(w, "capability_not_supported", "")
		return
	}
	rows := []QuoteModel{}
	if s.QuoteModels != nil && !s.Draining.Load() {
		rows = s.QuoteModels(op)
	}
	if action == "list" {
		if len(f) != 2 {
			quoteError(w, "unsupported_parameter", "request")
			return
		}
		items := []map[string]any{}
		for _, row := range rows {
			items = append(items, map[string]any{"model_id": row.Model, "operation": op, "unit": "gpu_minutes", "speed": row.Speeds, "stealth": []bool{false, true}})
		}
		JSON(w, 200, map[string]any{"source": "midjourney", "models": items})
		return
	}
	var count int
	if json.Unmarshal(f["model_id"], &model) != nil || model == "" {
		quoteError(w, "invalid_argument", "model_id")
		return
	}
	if json.Unmarshal(f["count"], &count) != nil || count < 1 {
		quoteError(w, "invalid_argument", "count")
		return
	}
	spec, ok := quoteObject(f["spec"])
	if !ok {
		quoteError(w, "invalid_argument", "spec")
		return
	}
	if len(f) != 5 {
		quoteError(w, "unsupported_parameter", "request")
		return
	}
	var selected QuoteModel
	for _, row := range rows {
		if row.Model == model {
			selected = row
			break
		}
	}
	if selected.Capability == "" {
		quoteError(w, "capability_not_supported", "")
		return
	}
	var speed string
	var stealth bool
	for key, v := range spec {
		switch key {
		case "speed":
			if json.Unmarshal(v, &speed) != nil || !slices.Contains(selected.Speeds, speed) {
				quoteError(w, "invalid_argument", "spec.speed")
				return
			}
		case "stealth":
			if string(v) == "null" || json.Unmarshal(v, &stealth) != nil {
				quoteError(w, "invalid_argument", "spec.stealth")
				return
			}
		default:
			quoteError(w, "unsupported_parameter", "spec")
			return
		}
	}
	req := Request{Organization: s.Store.Organization, Model: model, Capability: selected.Capability, Parameters: map[string]any{"speed": speed, "stealth": stealth}}
	speed, err := s.resolveQuoteSpeed(r, req)
	if err != nil {
		WriteError(w, err, false)
		return
	}
	out := map[string]any{"source": "midjourney", "model_id": model, "operation": op, "count": count, "unit": "gpu_minutes", "status": "unknown", "amount": nil, "reason": "default_speed_unknown"}
	if slices.Contains(selected.Speeds, speed) {
		req.Parameters["speed"] = speed
		out["reason"] = "estimate_unavailable"
		if amount := s.estimateMinutes(req); amount != "" {
			total, _ := new(big.Rat).SetString(amount)
			total.Mul(total, big.NewRat(int64(count), 1))
			scale := 0
			if dot := bytes.IndexByte([]byte(amount), '.'); dot >= 0 {
				scale = len(amount) - dot - 1
			}
			out["amount"], out["status"], out["reason"] = total.FloatString(scale), "estimated", nil
		}
	}
	JSON(w, 200, out)
}
