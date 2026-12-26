package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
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
	s.QuoteSupported = func(m, c string) bool { return m == "midjourney-v8.2" && c == "mj.v8_2.generate" }
	s.Estimate = func(r Request) (string, string) {
		if r.Parameters["speed"] == "fast" {
			return "0.75", "1.5"
		}
		return "", "3.0"
	}
	const base = `{"model_id":"midjourney-v8.2","capability_id":"mj.v8_2.generate"`
	for _, tc := range []struct {
		suffix, speed string
		amount        any
	}{
		{"}", "fast", "0.75"}, {`,"speed":"relax"}`, "relax", "0"}, {`,"speed":"turbo"}`, "turbo", nil},
	} {
		v := budgetPost(t, s, "/v1/budget", base+tc.suffix, "org", 200)
		if len(v) != 4 || v["speed"] != tc.speed || v["amount"] != tc.amount || v["unit"] != "gpu_minutes" || (v["reason"] == nil) != (tc.amount != nil) {
			t.Fatal(v)
		}
	}
	budgetPost(t, s, "/v1/budget", base+"}", "other", 403)
	for _, suffix := range []string{`,"speed":"bad"}`, `,"budget_limit":"1"}`, `,"prompt":"private"}`, "}{}"} {
		budgetPost(t, s, "/v1/budget", base+suffix, "org", 422)
	}
	budgetPost(t, s, "/v1/budget", strings.Replace(base, "midjourney-v8.2", "bad", 1)+"}", "org", 422)
	s.Ready = func(string) bool { return false }
	v := budgetPost(t, s, "/v1/budget", base+"}", "org", 200)
	if v["amount"] != nil || v["reason"] != "default_speed_unknown" {
		t.Fatal(v)
	}
	for _, field := range []string{"budget_limit", "budget_unit", "price_ceiling", "budget_per_call", "total_budget", "points", "platform_points"} {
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
