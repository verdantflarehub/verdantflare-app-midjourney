package server

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"io"
	"net/http"
	"strconv"
	"strings"
)

type Auth struct{ Internal, Management, Runtime, Organization string }

func token(r *http.Request, want string) bool {
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return want != "" && r.Header.Get("Authorization") == "Bearer "+got && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
func WriteError(w http.ResponseWriter, err error, management bool) {
	code, reason, account, status := "channel_unavailable", "", "", 503
	var e *Error
	var c *store.Conflict
	if errors.As(err, &e) {
		code, reason, account, status = e.Code, e.Reason, e.Account, e.Status
	} else if errors.As(err, &c) {
		code = c.Code
		status = 409
		switch strings.ToUpper(code) {
		case "INVALID_FIELD", "PROXY_NOT_ALLOWED":
			status = 422
		case "ACCOUNT_NOT_FOUND", "CALL_NOT_FOUND":
			status = 404
		case "PROXY_UNAVAILABLE":
			status = 503
		}
	}
	if management {
		code = strings.ToUpper(code)
	} else {
		code = strings.ToLower(code)
	}
	detail := map[string]any{"code": code}
	if reason != "" {
		detail["reason"] = reason
	}
	if account != "" {
		detail["account_id"] = account
	}
	if management {
		JSON(w, status, map[string]any{"schema_version": 1, "code": code, "error": detail})
		return
	}
	JSON(w, status, map[string]any{"schema_version": 1, "error": detail})
}

// writeReadError answers call_not_found only when the row truly does not
// exist: callers treat that 404 as proof the call was never admitted, so
// storage failures must stay a retryable 503.
func writeReadError(w http.ResponseWriter, e error) {
	if errors.Is(e, sql.ErrNoRows) {
		WriteError(w, failure("call_not_found", 404), false)
		return
	}
	WriteError(w, e, false)
}
func (a Auth) Execution(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !token(r, a.Internal) || r.Header.Get("X-Caller-Id") != "image-mcp" {
			WriteError(w, failure("unauthorized", 401), false)
			return
		}
		if r.Header.Get("X-Organization-Id") != a.Organization {
			WriteError(w, failure("forbidden", 403), false)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Management identity is accepted only behind the separate Studio credential.
// Runtime is restricted to activity and must not carry a dashboard user context.
func (a Auth) Admin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/activity" {
			if !token(r, a.Runtime) || r.Header.Get("X-User-Id") != "" || (r.Header.Get("X-Organization-Id") != "" && r.Header.Get("X-Organization-Id") != a.Organization) {
				WriteError(w, failure("forbidden", 403), true)
				return
			}
			next.ServeHTTP(w, r)
			return
		} else {
			if !token(r, a.Management) {
				WriteError(w, failure("unauthorized", 401), true)
				return
			}
			if strings.TrimSpace(r.Header.Get("X-User-Id")) == "" || strings.TrimSpace(r.Header.Get("X-Station-Id")) == "" || strings.TrimSpace(r.Header.Get("X-Request-Id")) == "" {
				WriteError(w, failure("forbidden", 403), true)
				return
			}
		}
		if r.Header.Get("X-Organization-Id") != a.Organization {
			WriteError(w, failure("forbidden", 403), true)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Service) Execution(a Auth) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/budget", s.budget)
	mux.HandleFunc("POST /v1/calls", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Request
			Limit          json.RawMessage `json:"budget_limit"`
			Unit           json.RawMessage `json:"budget_unit"`
			Ceiling        json.RawMessage `json:"price_ceiling"`
			PerCall        json.RawMessage `json:"budget_per_call"`
			Total          json.RawMessage `json:"total_budget"`
			Points         json.RawMessage `json:"points"`
			LegacyPoints   json.RawMessage `json:"platform_points"`
			Budget         json.RawMessage `json:"budget"`
			QuoteID        json.RawMessage `json:"quote_id"`
			Approval       json.RawMessage `json:"approval"`
			Approved       json.RawMessage `json:"approved"`
			ApprovalID     json.RawMessage `json:"approval_id"`
			BudgetApproved json.RawMessage `json:"budget_approved"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 90<<20))
		d.DisallowUnknownFields()
		if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF {
			WriteError(w, failure("invalid_field", 422), false)
			return
		}
		for _, old := range []struct {
			field string
			value json.RawMessage
		}{
			{"budget_limit", body.Limit}, {"budget_unit", body.Unit}, {"price_ceiling", body.Ceiling},
			{"budget_per_call", body.PerCall}, {"total_budget", body.Total},
			{"points", body.Points}, {"platform_points", body.LegacyPoints},
			{"budget", body.Budget},
			{"quote_id", body.QuoteID},
			{"approval", body.Approval},
			{"approved", body.Approved},
			{"approval_id", body.ApprovalID},
			{"budget_approved", body.BudgetApproved},
		} {
			field := old.field
			if _, nested := body.Parameters[field]; old.value != nil || nested {
				JSON(w, 422, map[string]any{
					"schema_version": 1, "accepted": false,
					"error": map[string]string{
						"code": "unsupported_parameter", "field": field,
						"message": "Update the client before submitting.",
					},
				})
				return
			}
		}
		c, e := s.Submit(r.Context(), body.Request)
		if e != nil {
			WriteError(w, e, false)
			return
		}
		JSON(w, 200, c)
	})
	readCall := func(w http.ResponseWriter, r *http.Request, id string, byKey bool) {
		c, e := s.Get(r.Context(), id, byKey)
		if e != nil {
			writeReadError(w, e)
			return
		}
		JSON(w, 200, c)
	}
	readResult := func(w http.ResponseWriter, r *http.Request, id string) {
		i, e := strconv.Atoi(r.URL.Query().Get("index"))
		if e != nil || i < 1 || i > 4 {
			WriteError(w, failure("invalid_field", 422), false)
			return
		}
		c, e := s.Get(r.Context(), id, false)
		if e != nil {
			writeReadError(w, e)
			return
		}
		if c.State != "succeeded" || i > len(c.Outputs) {
			reason := "output_not_ready"
			if c.Reason == "output_missing" || c.Reason == "output_refetch" {
				reason = "output_missing"
			}
			WriteError(w, &Error{"channel_unavailable", reason, c.Account, 503}, false)
			return
		}
		if c.Reason == "output_expired" {
			WriteError(w, &Error{"channel_unavailable", "output_expired", c.Account, 503}, false)
			return
		}
		dir, e := media.Dir(s.Root, c.ID)
		if e != nil {
			WriteError(w, e, false)
			return
		}
		b, e := media.Read(dir, c.Outputs[i-1])
		if e != nil {
			_ = s.RestoreOutputs(r.Context())
			WriteError(w, &Error{"channel_unavailable", "output_missing", c.Account, 503}, false)
			return
		}
		w.Header().Set("Content-Type", c.Outputs[i-1].MIME)
		w.Header().Set("X-Content-SHA256", c.Outputs[i-1].SHA256)
		w.Write(b)
	}
	mux.HandleFunc("GET /v1/calls/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.PathValue("rest"), "/")
		if key, ok := strings.CutPrefix(rest, "by-idempotency/"); ok && key != "" && !strings.Contains(key, "/") {
			readCall(w, r, key, true)
			return
		}
		if id, ok := strings.CutSuffix(rest, "/result"); ok && id != "" && !strings.Contains(id, "/") {
			readResult(w, r, id)
			return
		}
		if rest != "" && !strings.Contains(rest, "/") {
			readCall(w, r, rest, false)
			return
		}
		WriteError(w, failure("call_not_found", 404), false)
	})
	mux.HandleFunc("GET /v1/account", func(w http.ResponseWriter, r *http.Request) {
		var accounts []map[string]any
		e := s.Store.Write(r.Context(), func(t *store.Tx) error {
			all, e := store.Accounts(t)
			if e != nil {
				return e
			}
			for _, v := range all {
				if v.Archived {
					continue
				}
				state := "active"
				if v.Pause.Reason() != "" {
					state = "paused"
				}
				if !v.Enabled {
					state = "disabled"
				}
				accounts = append(accounts, map[string]any{"account_id": v.ID, "label": v.Label, "state": state, "pause_reason": v.Pause.Reason()})
			}
			return nil
		})
		if e != nil {
			WriteError(w, e, false)
			return
		}
		JSON(w, 200, map[string]any{"schema_version": 1, "accounts": accounts})
	})
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		if s.Catalog != nil {
			JSON(w, 200, s.Catalog())
			return
		}
		JSON(w, 200, map[string]any{"schema_version": 1, "channel_id": "midjourney", "capabilities": []any{}})
	})
	root := http.NewServeMux()
	root.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		value := map[string]any{"schema_version": 1, "alive": true}
		if s.Catalog != nil {
			if doc, ok := s.Catalog().(map[string]any); ok {
				value["first_validation_digest"] = doc["first_validation_digest"]
				value["first_validation_expires_at"] = doc["first_validation_expires_at"]
			}
		}
		JSON(w, 200, value)
	})
	root.Handle("/", a.Execution(mux))
	return root
}
