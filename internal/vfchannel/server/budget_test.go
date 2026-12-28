package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func budgetPost(t *testing.T, s *Service, path, body, org string, status int) map[string]any {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer internal")
	r.Header.Set("X-Organization-Id", org)
	r.Header.Set("X-Caller-Id", "image-mcp")
	w := httptest.NewRecorder()
	s.Execution(Auth{Internal: "internal", Organization: "org"}).ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var v map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestBudgetReadOnly(t *testing.T) {
	s := fixture(t)
	s.QuoteModels = func(op string) []QuoteModel {
		if op != "image.generate" {
			return nil
		}
		return []QuoteModel{{"midjourney-v8.2", "mj.v8_2.generate", []string{"fast", "turbo", "relax"}}}
	}
	s.Estimate = func(r Request) (string, string) {
		if r.Parameters["speed"] == "fast" {
			return "0.75", "1.5"
		}
		return "", "3.0"
	}
	const path = "/v1/budget"
	budgetPost(t, s, path, `{"model_id":"midjourney-v8.2","capability_id":"mj.v8_2.generate"}`, "org", 422)
	const base = `{"action":"quote","operation":"image.generate","model_id":"midjourney-v8.2","count":1,"spec":`
	for _, tc := range []struct {
		spec   string
		amount any
	}{
		{`{}`, "0.75"}, {`{"speed":"relax"}`, "0"}, {`{"speed":"turbo"}`, nil},
	} {
		v := budgetPost(t, s, path, base+tc.spec+"}", "org", 200)
		if v["amount"] != tc.amount || v["unit"] != "gpu_minutes" || (v["reason"] == nil) != (tc.amount != nil) {
			t.Fatal(v)
		}
	}
	budgetPost(t, s, path, base+"{}}", "other", 403)
	for _, spec := range []string{`{"speed":"bad"}`, `{"budget_limit":"1"}`, `{"prompt":"private"}`, "{}{}"} {
		budgetPost(t, s, path, base+spec+"}", "org", 422)
	}
	budgetPost(t, s, path, strings.Replace(base, "midjourney-v8.2", "bad", 1)+"{}}", "org", 422)
	s.Ready = func(string) bool { return false }
	v := budgetPost(t, s, path, base+"{}}", "org", 200)
	if v["amount"] != nil || v["reason"] != "default_speed_unknown" {
		t.Fatal(v)
	}
	for _, field := range []string{"budget_limit", "budget_unit", "price_ceiling", "budget_per_call", "total_budget", "points", "platform_points", "budget", "quote_id", "approval", "approved", "approval_id", "budget_approved"} {
		for _, body := range []string{`{"` + field + `":null}`, `{"parameters":{"` + field + `":0}}`} {
			r := budgetPost(t, s, "/v1/calls", body, "org", 422)
			e := r["error"].(map[string]any)
			if e["code"] != "unsupported_parameter" || e["field"] != field || e["message"] == nil || r["accepted"] != false {
				t.Fatal(e)
			}
		}
	}
	var count int
	if err := s.Store.DB.QueryRow("SELECT COUNT(*) FROM calls").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestUnknownEstimateAndPriorReceipt(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	r := request("original")
	r.Parameters["speed"] = "fast"
	first, err := s.Submit(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	var limit, estimate string
	if err = s.Store.DB.QueryRow("SELECT budget_limit,budget_estimate FROM calls").Scan(&limit, &estimate); err != nil || limit != "" || estimate != "" {
		t.Fatal(limit, estimate, err)
	}
	for _, prior := range []string{"", "0.5"} {
		hash, err := requestHash(r, &prior)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.Store.DB.Exec("UPDATE calls SET request_hash=?,budget_limit=?", hash, prior); err != nil {
			t.Fatal(err)
		}
		replay, err := s.Submit(ctx, r)
		if err != nil || replay.ID != first.ID {
			t.Fatal(replay, err)
		}
	}
	r.Parameters["prompt"] = "changed"
	if _, err = s.Submit(ctx, r); err == nil || err.Error() != "idempotency_conflict" {
		t.Fatal(err)
	}
}

func TestLegacyQueueRecoveryDoesNotSubmit(t *testing.T) {
	ctx := context.Background()
	for _, restart := range []bool{true, false} {
		s := fixture(t)
		s.Root = t.TempDir()
		r := request("legacy")
		r.Parameters["speed"] = "fast"
		first, err := s.Submit(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		limit := "1.5"
		old, err := requestHash(r, &limit)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.Store.DB.Exec("UPDATE calls SET budget_limit=?,budget_estimate='1',request_hash=? WHERE call_id=?", limit, old, first.ID); err != nil {
			t.Fatal(err)
		}
		if restart {
			if err = s.Store.Recover(ctx); err != nil {
				t.Fatal(err)
			}
		}
		w := &fakeWorker{}
		if err = s.StepAccount(ctx, "default", w); err != nil {
			t.Fatal(err)
		}
		if w.submits.Load() != 0 {
			t.Fatalf("legacy order submitted, restart=%v", restart)
		}
		if err = s.Store.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		replay, err := s.Submit(ctx, r)
		if err != nil || replay.ID != first.ID || replay.State != "failed" || replay.Accepted == nil || *replay.Accepted || replay.Reason != "unsupported_parameter" || replay.Revision != first.Revision+1 {
			t.Fatal(replay, err)
		}
		if replay.Field != "budget_limit" || !strings.Contains(replay.Message, "Update") {
			t.Fatal(replay)
		}
		var intact bool
		if err = s.Store.DB.QueryRow("SELECT budget_limit=? AND budget_estimate='1' AND request_hash=? AND submitted_at IS NULL AND finished_at IS NOT NULL FROM calls WHERE call_id=?", limit, old, first.ID).Scan(&intact); err != nil || !intact {
			t.Fatal(intact, err)
		}
		// A fresh order can use the account immediately. The retired request did not consume a slot.
		if _, err = s.Submit(ctx, request("new")); err != nil {
			t.Fatal(err)
		}
		if err = s.StepAccount(ctx, "default", w); err != nil || w.submits.Load() != 1 {
			t.Fatal(err, w.submits.Load())
		}
	}
}

func TestRecoveryPreservesLegacySubmissionEvidence(t *testing.T) {
	ctx := context.Background()
	s := fixture(t)
	for _, tc := range []struct {
		state                   string
		accepted                any
		job, reason, settlement string
	}{
		{"acceptance_unknown", nil, "", "submit_unknown", ""},
		{"running", 1, "remote", "", ""},
		{"succeeded", 1, "complete", "", "0.75"},
		{"failed", 0, "", "provider_submit_rejected", ""},
		{"queued", nil, "", "", ""},
		{"submitting", nil, "", "", ""},
	} {
		first, err := s.Submit(ctx, request(tc.state))
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Store.DB.Exec(`UPDATE calls SET budget_limit='1',state=?,accepted=?,provider_job_id=?,
			reason_code=?,settlement_amount=?,submitted_at=created_at WHERE call_id=?`,
			tc.state, tc.accepted, tc.job, tc.reason, tc.settlement, first.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Store.Recover(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err = s.Claim(ctx, first.ID, time.Now()); err == nil {
			t.Fatal("reclaimed", tc.state)
		}
		want, reason, rev := tc.state, tc.reason, first.Revision
		if want == "submitting" {
			want, reason, rev = "acceptance_unknown", "restart_during_submit", rev+1
		}
		got, err := s.Get(ctx, first.ID, false)
		if err != nil || got.State != want || got.Reason != reason || got.Job != tc.job || got.Field != "" || got.Revision != rev {
			t.Fatal(tc.state, got, err)
		}
		var preserved bool
		err = s.Store.DB.QueryRow(`SELECT budget_limit='1' AND accepted IS ? AND settlement_amount=? AND submitted_at=created_at
			FROM calls WHERE call_id=?`, tc.accepted, tc.settlement, first.ID).Scan(&preserved)
		if err != nil || !preserved {
			t.Fatal(tc.state, err)
		}
	}
}

func TestBudgetJobs(t *testing.T) {
	s := fixture(t)
	s.QuoteModels = func(op string) []QuoteModel {
		if op != "image.generate" {
			return nil
		}
		return []QuoteModel{{"midjourney-v9", "mj.v9.generate", []string{"fast", "turbo", "relax"}}}
	}
	s.Estimate = func(req Request) (string, string) {
		if req.Parameters["speed"] == "fast" {
			return "0.75", "1.5"
		}
		return "", "3.0"
	}
	const path = "/v1/budget"
	const start = `{"action":"quote","operation":"image.generate","count":3,"model_id":"midjourney-v9","spec":`
	list := budgetPost(t, s, path, `{"action":"list","operation":"image.generate"}`, "org", 200)
	if len(list["models"].([]any)) != 1 || list["source"] != "midjourney" {
		t.Fatal(list)
	}
	for _, tc := range []struct {
		spec   string
		amount any
		status string
	}{
		{`{}`, "2.25", "estimated"}, {`{"speed":"relax","stealth":true}`, "0", "estimated"}, {`{"speed":"turbo"}`, nil, "unknown"},
	} {
		got := budgetPost(t, s, path, start+tc.spec+"}", "org", 200)
		if got["status"] != tc.status || got["amount"] != tc.amount || got["count"] != float64(3) || got["unit"] != "gpu_minutes" || len(got) != 8 {
			t.Fatal(got)
		}
	}
	for _, spec := range []string{`{"speed":null}`, `{"stealth":null}`, `{"speed":"fast","speed":"relax"}`, `{"prompt":"x"}`, `null`} {
		budgetPost(t, s, path, start+spec+"}", "org", 422)
	}
	budgetPost(t, s, path, strings.Replace(start, "3", "0", 1)+"{}}", "org", 422)
	s.Ready = func(string) bool { return false }
	if got := budgetPost(t, s, path, start+"{}}", "org", 200); got["reason"] != "default_speed_unknown" {
		t.Fatal(got)
	}
}
