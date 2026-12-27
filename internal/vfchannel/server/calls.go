package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/cyberphone/json-canonicalization/go/src/webpki.org/jsoncanonicalizer"
	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"maps"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Input struct {
	Role    string `json:"role"`
	Ordinal int    `json:"ordinal"`
	MIME    string `json:"mime"`
	Bytes   []byte `json:"bytes"`
}
type Request struct {
	defaultSpeed bool
	Source       string         `json:"-"`
	Organization string         `json:"organization_id"`
	Project      string         `json:"project_id"`
	User         string         `json:"user_id"`
	Task         string         `json:"domain_task_id"`
	Key          string         `json:"idempotency_key"`
	Account      *string        `json:"channel_account_id"`
	Capability   string         `json:"capability_id"`
	Model        string         `json:"model_id"`
	Parameters   map[string]any `json:"parameters"`
	Inputs       []Input        `json:"inputs"`
	Validation   bool           `json:"validation_run"`
	Digest       string         `json:"first_validation_digest"`
	ResubmitOf   string         `json:"resubmit_of"`
}
type Call struct {
	Schema   int            `json:"schema_version"`
	ID       string         `json:"call_id"`
	Account  string         `json:"account_id"`
	Pinned   bool           `json:"account_pinned"`
	Accepted *bool          `json:"accepted"`
	State    string         `json:"state"`
	Reason   string         `json:"reason_code"`
	Field    string         `json:"field,omitempty"`
	Message  string         `json:"message,omitempty"`
	Job      string         `json:"provider_job_id,omitempty"`
	Revision int64          `json:"revision"`
	Outputs  []media.Output `json:"outputs"`
}
type Gate func(*store.Tx, Request) error
type Service struct {
	mediaMu        sync.RWMutex
	accountLocks   sync.Map
	Store          *store.Store
	Draining       atomic.Bool
	Ready          func(string) bool
	Admission      Gate
	Estimate       func(Request) (string, string)
	QuoteSupported func(string, string) bool
	QuoteModels    func(string) []QuoteModel
	Root           string
	Catalog        func() any
	CanRefetch     func(context.Context, string, string) bool
}
type Error struct {
	Code, Reason, Account string
	Status                int
}

func (e *Error) Error() string               { return e.Code }
func failure(code string, status int) *Error { return &Error{Code: code, Status: status} }
func requestHash(r Request, legacyLimit *string) (string, error) {
	type digestInput struct {
		Role    string `json:"role"`
		Ordinal int    `json:"ordinal"`
		SHA     string `json:"sha256"`
		MIME    string `json:"mime"`
		Length  int    `json:"byte_length"`
	}
	inputs := make([]digestInput, 0, len(r.Inputs))
	for _, i := range r.Inputs {
		h := sha256.Sum256(i.Bytes)
		inputs = append(inputs, digestInput{i.Role, i.Ordinal, hex.EncodeToString(h[:]), i.MIME, len(i.Bytes)})
	}
	sort.Slice(inputs, func(i, j int) bool {
		if inputs[i].Role != inputs[j].Role {
			return inputs[i].Role < inputs[j].Role
		}
		return inputs[i].Ordinal < inputs[j].Ordinal
	})
	value := map[string]any{"organization_id": r.Organization, "project_id": r.Project, "user_id": r.User, "domain_task_id": r.Task, "requested_account": r.Account, "capability_id": r.Capability, "model_id": r.Model, "parameters": r.Parameters, "inputs": inputs, "resubmit_of": r.ResubmitOf, "default_speed": r.defaultSpeed}
	// Only reconstruct the old shape when reading a pre-migration row.
	if legacyLimit != nil {
		value["budget_limit"], value["budget_unit"] = *legacyLimit, ""
		if *legacyLimit != "" {
			value["budget_unit"] = "gpu_minutes"
		}
	}
	b, e := json.Marshal(value)
	if e != nil {
		return "", e
	}
	b, e = jsoncanonicalizer.Transform(b)
	if e != nil {
		return "", e
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}
func ReadCall(t *store.Tx, where string, args ...any) (Call, error) {
	c := Call{Schema: 1, Outputs: []media.Output{}}
	var accepted sql.NullBool
	var legacyLimit bool
	e := t.Row("SELECT call_id,account_id,account_pinned,accepted,state,reason_code,provider_job_id,revision,budget_limit<>'' FROM calls WHERE "+where, args...).Scan(&c.ID, &c.Account, &c.Pinned, &accepted, &c.State, &c.Reason, &c.Job, &c.Revision, &legacyLimit)
	if e != nil {
		return c, e
	}
	if accepted.Valid {
		c.Accepted = &accepted.Bool
	}
	if legacyLimit && c.Reason == "unsupported_parameter" && c.State == "failed" && accepted.Valid && !accepted.Bool {
		c.Field = "budget_limit"
		c.Message = "Update the client before submitting."
	}
	rows, e := t.Query("SELECT idx,kind,mime,width,height,sha256,path FROM call_outputs WHERE call_id=? ORDER BY idx", c.ID)
	if e != nil {
		return c, e
	}
	defer rows.Close()
	for rows.Next() {
		var o media.Output
		if e = rows.Scan(&o.Index, &o.Kind, &o.MIME, &o.Width, &o.Height, &o.SHA256, &o.Filename); e != nil {
			return c, e
		}
		c.Outputs = append(c.Outputs, o)
	}
	return c, rows.Err()
}
func (s *Service) Get(ctx context.Context, id string, byKey bool) (Call, error) {
	var c Call
	e := s.Store.Write(ctx, func(t *store.Tx) error {
		where := "call_id=? AND organization_id=?"
		if byKey {
			where = "idempotency_key=? AND organization_id=?"
		}
		var e error
		c, e = ReadCall(t, where, id, s.Store.Organization)
		return e
	})
	return c, e
}
func (s *Service) Submit(ctx context.Context, r Request) (Call, error) {
	s.mediaMu.RLock()
	defer s.mediaMu.RUnlock()
	if r.Organization != s.Store.Organization {
		return Call{}, failure("forbidden", 403)
	}
	if r.Key == "" || r.Task == "" || r.Project == "" || r.User == "" {
		return Call{}, failure("invalid_field", 422)
	}
	r.Parameters = maps.Clone(r.Parameters)
	r.defaultSpeed = false
	if r.Parameters == nil {
		r.Parameters = map[string]any{}
	}
	if _, ok := r.Parameters["speed"]; !ok {
		r.defaultSpeed = true
		r.Parameters["speed"] = "fast"
	}
	hash, e := requestHash(r, nil)
	if e != nil {
		return Call{}, failure("invalid_field", 422)
	}
	var out Call
	e = s.Store.Write(ctx, func(t *store.Tx) error {
		var old, priorLimit string
		e := t.Row("SELECT request_hash,budget_limit FROM calls WHERE organization_id=? AND idempotency_key=?", r.Organization, r.Key).Scan(&old, &priorLimit)
		if e == nil {
			if old != hash {
				previous, err := requestHash(r, &priorLimit)
				if err != nil || previous != old {
					return failure("idempotency_conflict", 409)
				}
			}
			out, e = ReadCall(t, "organization_id=? AND idempotency_key=?", r.Organization, r.Key)
			return e
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if s.Draining.Load() {
			return &Error{"channel_unavailable", "draining", "", 503}
		}
		if r.Source == "studio-ui" {
			if e = validateStudioAdmission(r); e != nil {
				return e
			}
		} else {
			if s.Admission == nil {
				return failure("capability_not_supported", 422)
			}
			if e = validate(r); e != nil {
				return e
			}
		}
		if r.Source == "studio-ui" {
			if e = validate(r); e != nil {
				return e
			}
		}
		a, e := s.selectAccount(t, r)
		if e != nil {
			return e
		}
		if r.defaultSpeed {
			policy, err := store.ParsePolicy(a.Policy)
			if err != nil {
				return err
			}
			r.Parameters["speed"] = policy.Speed
		}
		if r.Source != "studio-ui" {
			if e = s.Admission(t, r); e != nil {
				return e
			}
		}
		estimate := s.estimateMinutes(r)
		if r.ResubmitOf != "" {
			var state, reason string
			if e = t.Row("SELECT state,reason_code FROM calls WHERE call_id=? AND organization_id=?", r.ResubmitOf, r.Organization).Scan(&state, &reason); e != nil || state != "failed" || reason != "resubmit_allowed" {
				return failure("invalid_field", 422)
			}
			var n int
			if e = t.Row("SELECT count(*) FROM calls WHERE resubmit_of=?", r.ResubmitOf).Scan(&n); e != nil {
				return e
			}
			if n != 0 {
				return failure("idempotency_conflict", 409)
			}
		}
		id := store.NewID("call_")
		params := map[string]any{}
		for k, v := range r.Parameters {
			if k != "prompt" {
				params[k] = v
			}
		}
		b, e := json.Marshal(params)
		if e != nil {
			return e
		}
		var resubmit any
		if r.ResubmitOf != "" {
			resubmit = r.ResubmitOf
		}
		source := r.Source
		if source == "" {
			source = "image-mcp"
		}
		_, e = t.Exec(`INSERT INTO calls(call_id,organization_id,idempotency_key,request_hash,domain_task_id,project_id,user_id,source,account_id,account_pinned,requested_account,capability_id,model_id,speed,state,budget_estimate,params_json,validation_run,resubmit_of,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,'queued',?,?,?,?,?)`, id, r.Organization, r.Key, hash, r.Task, r.Project, r.User, source, a.ID, r.Account != nil, r.Account, r.Capability, r.Model, r.Parameters["speed"], estimate, string(b), r.Validation, resubmit, store.Stamp())
		if e != nil {
			return e
		}
		_, e = t.Exec("INSERT INTO prompt_vault(call_id,prompt) VALUES(?,?)", id, r.Parameters["prompt"])
		if e != nil {
			return e
		}
		for _, input := range r.Inputs {
			if s.Root == "" {
				return fmt.Errorf("input root required")
			}
			name, digest, err := media.PersistInput(s.Root, id, input.Role, input.Ordinal, input.Bytes)
			if err != nil {
				return err
			}
			if _, err = t.Exec("INSERT INTO call_inputs(call_id,role,ordinal,sha256,path) VALUES(?,?,?,?,?)", id, input.Role, input.Ordinal, digest, name); err != nil {
				return err
			}
		}
		out, e = ReadCall(t, "call_id=?", id)
		return e
	})
	return out, e
}
func validateStudioAdmission(r Request) error {
	normal := 0
	for _, in := range r.Inputs {
		if in.Role != "style" {
			normal++
		}
	}
	if normal > 4 {
		return failure("invalid_field", 422)
	}
	switch {
	case r.Model == "midjourney-v9" && r.Capability == "mj.v9.generate":
		return nil
	case r.Model == "midjourney-v8.2" && r.Capability == "mj.v8_2.generate":
		return nil
	case r.Model == "midjourney-v8.2" && r.Capability == "mj.v8_2.edit":
		if normal < 1 {
			return failure("invalid_field", 422)
		}
		return nil
	case r.Model == "midjourney-niji-8" && r.Capability == "mj.niji_8.generate":
		return nil
	case r.Model == "midjourney-niji-8" && r.Capability == "mj.niji_8.edit":
		if normal < 1 {
			return failure("invalid_field", 422)
		}
		return nil
	default:
		return failure("capability_not_supported", 422)
	}
}

// ValidateEditSource also protects workers restoring previously queued calls.
func (r Request) ValidateEditSource() error {
	if r.Parameters["mode"] == "edit_add" {
		if r.Capability != "mj.v8_2.edit" || r.Model != "midjourney-v8.2" || len(r.Inputs) != 2 ||
			r.Inputs[0].Role != "source" || r.Inputs[0].Ordinal != 0 || r.Inputs[1].Role != "image_prompt" || r.Inputs[1].Ordinal != 1 {
			return failure("invalid_field", 422)
		}
	}
	if r.Capability == "mj.v8_2.inpaint" {
		if r.Model != "midjourney-v8.2" || len(r.Inputs) != 3 || r.Parameters["mode"] != "inpaint" {
			return failure("invalid_field", 422)
		}
		for i, role := range []string{"source", "mask", "image_prompt"} {
			if r.Inputs[i].Role != role || r.Inputs[i].Ordinal != i {
				return failure("invalid_field", 422)
			}
		}
		return nil
	}
	if r.Parameters["mode"] == "inpaint" {
		return failure("invalid_field", 422)
	}
	for _, in := range r.Inputs {
		if in.Role == "mask" {
			return failure("invalid_field", 422)
		}
	}
	if !strings.HasSuffix(r.Capability, ".edit") {
		return nil
	}
	sources := 0
	for _, in := range r.Inputs {
		if in.Role == "source" {
			sources++
		}
	}
	if sources != 1 {
		return failure("invalid_field", 422)
	}
	return nil
}

// ValidateImageWeight also runs before a restored call uploads any inputs.
func (r Request) ValidateImageWeight(iw *float64, mode string) error {
	if iw == nil {
		return nil
	}
	if r.Model != "midjourney-v9" || r.Capability != "mj.v9.generate" || (mode != "" && mode != "generate") {
		return failure("unsupported_parameter", 422)
	}
	for _, input := range r.Inputs {
		if input.Role == "image_prompt" {
			return nil
		}
	}
	return failure("iw_requires_image_prompt", 422)
}

func validate(r Request) error {
	if err := r.ValidateEditSource(); err != nil {
		return err
	}
	var p struct {
		AR           string   `json:"ar"`
		HD           bool     `json:"hd"`
		Raw          bool     `json:"raw"`
		Thinking     bool     `json:"thinking"`
		Seed         *int64   `json:"seed"`
		IW           *float64 `json:"iw"`
		Stylize      *int     `json:"stylize"`
		Weird        *int     `json:"weird"`
		Chaos        *int     `json:"chaos"`
		Sref         string   `json:"sref"`
		StyleWeights []int    `json:"style_weights"`
		Sw           *int     `json:"sw"`
		No           string   `json:"no"`
		Personalize  string   `json:"personalize"`
		Mode         string   `json:"mode"`
		Stealth      bool     `json:"stealth"`
	}
	b, err := json.Marshal(r.Parameters)
	if err != nil || json.Unmarshal(b, &p) != nil {
		return failure("invalid_field", 422)
	}
	version := "9"
	switch r.Model {
	case "", "midjourney-v9":
		version = "9"
	case "midjourney-v8.2":
		version = "8.2"
	case "midjourney-niji-8":
		version = "niji 8"
	default:
		return failure("invalid_field", 422)
	}
	if err := r.ValidateImageWeight(p.IW, p.Mode); err != nil {
		return err
	}
	if p.Thinking && version != "9" {
		return failure("unsupported_parameter", 422)
	}
	if p.Mode != "" && p.Mode != "generate" && p.Mode != "edit" && p.Mode != "edit_add" && !(p.Mode == "inpaint" && r.Capability == "mj.v8_2.inpaint") {
		return failure("invalid_field", 422)
	}
	var srefs []string
	if strings.TrimSpace(p.Sref) != "" {
		srefs = strings.Fields(p.Sref)
		if len(srefs) > 8 {
			return failure("invalid_field", 422)
		}
		for _, tok := range srefs {
			if strings.HasPrefix(tok, "-") {
				return failure("unsupported_parameter", 422)
			}
		}
	}
	var negs []string
	if strings.TrimSpace(p.No) != "" {
		if strings.Contains(p.No, "--") {
			return failure("unsupported_parameter", 422)
		}
		for _, part := range strings.Split(p.No, ",") {
			tok := strings.TrimSpace(part)
			if tok == "" {
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return failure("unsupported_parameter", 422)
			}
			negs = append(negs, tok)
		}
	}
	profile := strings.TrimSpace(p.Personalize)
	if profile != "" {
		if len(profile) > 64 || strings.Contains(profile, "--") || strings.HasPrefix(profile, "-") || strings.ContainsAny(profile, " \t\r\n") {
			return failure("invalid_field", 422)
		}
	}
	if _, err = (mjapi.Params{Version: version, AR: p.AR, HD: p.HD, StyleRaw: p.Raw, Thinking: p.Thinking, Seed: p.Seed, IW: p.IW, Stylize: p.Stylize, Weird: p.Weird, Chaos: p.Chaos, Sref: srefs, Sw: p.Sw, No: negs, Profile: profile}).Validate(); err != nil {
		return failure("invalid_field", 422)
	}
	if _, ok := r.Parameters["upscale"]; ok {
		return failure("unsupported_parameter", 422)
	}
	for k := range r.Parameters {
		switch k {
		case "prompt", "speed", "ar", "hd", "raw", "thinking", "seed", "iw", "stylize", "weird", "chaos", "sref", "style_weights", "sw", "no", "personalize", "mode", "stealth":
		default:
			return failure("unsupported_parameter", 422)
		}
	}
	prompt, ok := r.Parameters["prompt"].(string)
	if !ok || strings.TrimSpace(prompt) == "" {
		return failure("invalid_field", 422)
	}
	// Suffix flags must come from structured parameters; this also closes cref,
	// draft, version and URL injection through free-form text.
	if strings.Contains(prompt, "--") {
		return failure("unsupported_parameter", 422)
	}
	speed, ok := r.Parameters["speed"].(string)
	if !ok || (speed != "relax" && speed != "fast" && speed != "turbo") {
		return failure("invalid_field", 422)
	}
	styleCount := 0
	for _, i := range r.Inputs {
		if i.Role == "style" {
			if styleCount >= len(p.StyleWeights) || i.Ordinal != len(r.Inputs)-len(p.StyleWeights)+styleCount ||
				p.StyleWeights[styleCount] < 1 || p.StyleWeights[styleCount] > 100 {
				return failure("invalid_style_references", 422)
			}
			styleCount++
		}
		if i.Ordinal < 0 || (i.Role != "source" && i.Role != "mask" && i.Role != "image_prompt" && i.Role != "style") {
			return failure("invalid_field", 422)
		}
		if info, e := media.Inspect(i.Bytes); e != nil || (i.MIME != "" && i.MIME != info.MIME) {
			return failure("invalid_field", 422)
		}
	}
	if styleCount != len(p.StyleWeights) || styleCount > 4 || len(r.Inputs)-styleCount > 4 ||
		(styleCount > 0 && styleCount == len(r.Inputs) && strings.HasSuffix(r.Capability, ".edit")) {
		return failure("invalid_style_references", 422)
	}
	return nil
}
func (s *Service) selectAccount(t *store.Tx, r Request) (store.Account, error) {
	all, e := store.Accounts(t)
	if e != nil {
		return store.Account{}, e
	}
	type candidate struct {
		a store.Account
		n int
	}
	var candidates []candidate
	for _, a := range all {
		if r.Account != nil && a.ID != *r.Account {
			continue
		}
		reason := ""
		if a.Archived || !a.Enabled {
			reason = "account_disabled"
		} else {
			a.Pause.Expire(time.Now())
			reason = a.Pause.Reason()
			if reason == "" && (s.Ready == nil || !s.Ready(a.ID)) {
				reason = "browser_unavailable"
			}
		}
		var cached struct {
			Relax   bool   `json:"can_relax"`
			Private bool   `json:"can_private"`
			User    string `json:"mj_user_id"`
		}
		if e = json.Unmarshal(a.Cached, &cached); e != nil {
			return a, e
		}
		policy, err := store.ParsePolicy(a.Policy)
		if err != nil {
			return a, err
		}
		speed := r.Parameters["speed"]
		if r.defaultSpeed {
			speed = policy.Speed
		}
		if reason == "" && cached.User == "" {
			reason = "authorization_required"
		}
		if reason == "" && ((speed == "relax" && !cached.Relax) || (speed == "turbo" && !policy.AllowTurbo) || (r.Parameters["stealth"] == true && !cached.Private)) {
			reason = "speed_not_allowed"
		}
		if reason != "" {
			if r.Account != nil {
				if reason == "account_disabled" {
					return a, failure(reason, 409)
				}
				return a, &Error{"channel_unavailable", reason, a.ID, 503}
			}
			continue
		}
		n, e := store.Pending(t, a.ID, true)
		if e != nil {
			return a, e
		}
		candidates = append(candidates, candidate{a, n})
	}
	if len(candidates) == 0 {
		if r.Account != nil {
			return store.Account{}, failure("account_not_found", 404)
		}
		return store.Account{}, &Error{"channel_unavailable", "no_available_account", "", 503}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.a.Priority != b.a.Priority {
			return a.a.Priority < b.a.Priority
		}
		if a.n != b.n {
			return a.n < b.n
		}
		if !a.a.Throttle.Last.Equal(b.a.Throttle.Last) {
			return a.a.Throttle.Last.Before(b.a.Throttle.Last)
		}
		return a.a.ID < b.a.ID
	})
	return candidates[0].a, nil
}

func (s *Service) CommitOutputs(ctx context.Context, m media.Manifest) error {
	return s.Store.Write(ctx, func(t *store.Tx) error {
		c, e := ReadCall(t, "call_id=? AND organization_id=?", m.CallID, s.Store.Organization)
		if e != nil {
			return e
		}
		if c.State == "succeeded" {
			return nil
		}
		if c.State != "running" || c.Job != m.JobID {
			return fmt.Errorf("result state mismatch")
		}
		for _, o := range m.Outputs {
			if _, e = t.Exec("INSERT INTO call_outputs VALUES(?,?,?,?,?,?,?,?)", c.ID, o.Index, o.Kind, o.SHA256, o.MIME, o.Width, o.Height, o.Filename); e != nil {
				return e
			}
		}
		r, e := t.Exec("UPDATE calls SET state='succeeded',reason_code='',finished_at=?,revision=revision+1 WHERE call_id=? AND revision=?", store.Stamp(), c.ID, c.Revision)
		return store.CheckCAS(r, e)
	})
}
