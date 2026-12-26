package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ehmo/mj/internal/vfchannel/scheduler"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"time"
)

const (
	ReasonLocalValidationRejected  = "local_validation_rejected"
	ReasonSubmitRejected           = "submit_rejected"
	ReasonPromptModerationRejected = "prompt_moderation_rejected"
	ReasonProviderSubmitRejected   = "provider_submit_rejected"
)

// SubmitRejection carries a stable reason_code for an explicit 4xx submission
// rejection (e.g. prompt moderation softban or provider failure[]). Unlike
// transport errors, it proves non-admission and never triggers submission_unknown.
type SubmitRejection struct {
	Reason string
}

func (e *SubmitRejection) Error() string {
	if e == nil || e.Reason == "" {
		return ReasonSubmitRejected
	}
	return e.Reason
}

// Claim is the sole queued -> submitting transition. It persists intent and
// throttle state before the caller sends exactly one upstream request.
func (s *Service) Claim(ctx context.Context, id string, now time.Time) (Call, error) {
	return s.claimAccount(ctx, id, "", now)
}
func (s *Service) claimAccount(ctx context.Context, id, account string, now time.Time) (Call, error) {
	var out Call
	e := s.Store.Write(ctx, func(t *store.Tx) error {
		c, e := ReadCall(t, "call_id=?", id)
		if e != nil {
			return e
		}
		if c.State != "queued" || s.Draining.Load() || (account != "" && c.Account != account) {
			return fmt.Errorf("not claimable")
		}
		a, e := store.FindAccount(t, c.Account)
		if e != nil {
			return e
		}
		a.Pause.Expire(now)
		if !a.Enabled || a.Archived || a.Pause.Reason() != "" || s.Ready == nil || !s.Ready(a.ID) {
			return fmt.Errorf("account not available")
		}
		var policy struct {
			Gap      int `json:"min_submit_gap_seconds"`
			Inflight int `json:"max_inflight_jobs"`
			Daily    int `json:"daily_submit_limit"`
		}
		if e = json.Unmarshal(a.Policy, &policy); e != nil {
			return e
		}
		if policy.Gap < 12 || policy.Inflight < 1 {
			return fmt.Errorf("invalid policy")
		}
		pending, e := store.Pending(t, a.ID, false)
		if e != nil {
			return e
		}
		if pending >= policy.Inflight || now.Before(a.Throttle.Next(policy.Gap)) {
			return fmt.Errorf("throttled")
		}
		day := now.UTC().Format("2006-01-02")
		if a.Throttle.Day != day {
			a.Throttle.Day = day
			a.Throttle.Count = 0
		}
		if policy.Daily > 0 && a.Throttle.Count >= policy.Daily {
			return fmt.Errorf("daily limit")
		}
		a.Throttle.Last = now
		a.Throttle.Count++
		if e = store.SavePause(t, a); e != nil {
			return e
		}
		r, e := t.Exec("UPDATE calls SET state='submitting',submitted_at=?,revision=revision+1 WHERE call_id=? AND state='queued' AND budget_limit='' AND revision=?", now.UTC().Format(time.RFC3339Nano), id, c.Revision)
		if e = store.CheckCAS(r, e); e != nil {
			return e
		}
		out, e = ReadCall(t, "call_id=?", id)
		return e
	})
	return out, e
}

// SubmissionResult stores only stable metadata, never provider error bodies.
func (s *Service) SubmissionResult(ctx context.Context, id, job string, status int, transportErr error) error {
	return s.Store.Write(ctx, func(t *store.Tx) error {
		c, e := ReadCall(t, "call_id=?", id)
		if e != nil {
			return e
		}
		if c.State != "submitting" {
			return fmt.Errorf("invalid submission state")
		}
		state, reason := "acceptance_unknown", "submit_unknown"
		var accepted any
		var finished any
		var rej *SubmitRejection
		explicitReject := errors.As(transportErr, &rej)
		if transportErr == nil && status >= 200 && status < 300 && job != "" {
			state = "running"
			reason = ""
			accepted = true
		} else if (transportErr == nil || explicitReject) && status >= 400 && status < 500 && status != 408 {
			state = "failed"
			reason = ReasonSubmitRejected
			if explicitReject && rej != nil && rej.Reason != "" {
				reason = rej.Reason
			}
			accepted = false
			finished = store.Stamp()
		}
		r, e := t.Exec("UPDATE calls SET state=?,accepted=?,provider_job_id=?,reason_code=?,finished_at=?,revision=revision+1 WHERE call_id=? AND revision=?", state, accepted, job, reason, finished, id, c.Revision)
		if e = store.CheckCAS(r, e); e != nil {
			return e
		}
		a, e := store.FindAccount(t, c.Account)
		if e != nil {
			return e
		}
		policy, e := store.ParsePolicy(a.Policy)
		if e != nil {
			return e
		}
		a.Throttle.Result(status)
		block := ""
		switch status {
		case 401:
			block = "authorization_required"
		case 403:
			block = "cloudflare_challenge"
		case 429:
			if a.Throttle.Consecutive >= policy.Threshold {
				block = "rate_limited"
			}
		}
		if state == "acceptance_unknown" {
			block = "submission_unknown"
		}
		if block != "" {
			cause := scheduler.Cause{Since: time.Now().UTC(), CallID: id}
			if (block == "rate_limited" || block == "cloudflare_challenge") && policy.Cooldown > 0 {
				until := time.Now().UTC().Add(time.Duration(policy.Cooldown) * time.Minute)
				cause.Until = &until
			}
			a.Pause.Blocks[block] = cause
		}
		if e = store.SavePause(t, a); e != nil {
			return e
		}
		return nil
	})
}

// Reconcile never resubmits. bindVerified must result from a read-only query
// on c.Account; caller may not trust a job ID supplied by a browser client.
func (s *Service) Reconcile(ctx context.Context, id, operation, hash, action, job string, revision int64, bindVerified func(context.Context, string, string) error) (json.RawMessage, error) {
	return s.Store.Operation(ctx, operation, "reconcile", hash, func(t *store.Tx) (json.RawMessage, error) {
		c, e := ReadCall(t, "call_id=? AND organization_id=?", id, s.Store.Organization)
		if e != nil {
			return nil, e
		}
		if c.State != "acceptance_unknown" {
			return nil, &store.Conflict{Code: "RECONCILE_NOT_ALLOWED"}
		}
		if revision != c.Revision {
			return nil, &store.Conflict{Code: "REVISION_CONFLICT"}
		}
		state, reason := "failed", "confirmed_not_accepted"
		accepted := false
		var finished any = store.Stamp()
		switch action {
		case "bind_job":
			if bindVerified == nil || bindVerified(ctx, c.Account, job) != nil {
				return nil, &store.Conflict{Code: "RECONCILE_NOT_ALLOWED"}
			}
			if job == "" {
				return nil, &store.Conflict{Code: "INVALID_FIELD"}
			}
			var n int
			if e = t.Row("SELECT count(*) FROM calls WHERE provider_job_id=?", job).Scan(&n); e != nil {
				return nil, e
			}
			if n != 0 {
				return nil, &store.Conflict{Code: "RECONCILE_NOT_ALLOWED"}
			}
			state = "running"
			reason = ""
			accepted = true
			finished = nil
		case "confirm_failed":
		case "allow_resubmit":
			reason = "resubmit_allowed"
		default:
			return nil, &store.Conflict{Code: "INVALID_FIELD"}
		}
		r, e := t.Exec("UPDATE calls SET state=?,reason_code=?,accepted=?,provider_job_id=?,finished_at=?,revision=revision+1 WHERE call_id=? AND revision=?", state, reason, accepted, job, finished, id, revision)
		if e = store.CheckCAS(r, e); e != nil {
			return nil, e
		}
		if e = store.Audit(t, c.Account, "system", "reconcile", map[string]string{"call_id": id, "action": action}); e != nil {
			return nil, e
		}
		out, e := ReadCall(t, "call_id=?", id)
		if e != nil {
			return nil, e
		}
		return json.Marshal(out)
	})
}
