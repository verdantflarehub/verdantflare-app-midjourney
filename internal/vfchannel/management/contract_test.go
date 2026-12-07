package management

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ehmo/mj/internal/vfchannel/desktop"
	"github.com/ehmo/mj/internal/vfchannel/proxy"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func fixture(t *testing.T) (*API, http.Handler) {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "db"), "org")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	a := &API{Store: db, MaxSlots: 4, MaxAccounts: 16, Proxy: proxy.Policy{Default: "http://proxy.svc.cluster.local:1080", Hosts: []string{"proxy.svc.cluster.local"}, MinPort: 1080, MaxPort: 1099}, SlotState: func(string) string { return "ready" }}
	a.Service = &server.Service{Store: db, Catalog: func() any { return map[string]any{"schema_version": 1, "capabilities": []any{}} }}
	return a, a.Handler(server.Auth{Management: "manage", Runtime: "runtime", Internal: "internal", Organization: "org"})
}
func studioRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer manage")
	r.Header.Set("X-User-Id", "user")
	r.Header.Set("X-Organization-Id", "org")
	r.Header.Set("X-Station-Id", "station")
	r.Header.Set("X-Request-Id", "request")
	return r
}
func invoke(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, studioRequest(method, path, body))
	return w
}
func expect(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("got %d %s want %d", w.Code, w.Body.String(), status)
	}
	if code != "" && !strings.Contains(w.Body.String(), `"code":"`+code+`"`) {
		t.Fatal(w.Body.String())
	}
}
func TestRealStudioAndRuntimeAuth(t *testing.T) {
	_, h := fixture(t)
	for _, tc := range []struct {
		name, token, remove, org, path string
		status                         int
	}{
		{"studio", "manage", "", "org", "/v1/accounts/search", 200},
		{"missing-user", "manage", "X-User-Id", "org", "/v1/accounts/search", 403},
		{"missing-station", "manage", "X-Station-Id", "org", "/v1/accounts/search", 403},
		{"missing-request", "manage", "X-Request-Id", "org", "/v1/accounts/search", 403},
		{"cross-org", "manage", "", "other", "/v1/accounts/search", 403},
		{"missing-org", "manage", "", "", "/v1/accounts/search", 403},
		{"execution-token", "internal", "", "org", "/v1/accounts/search", 401},
		{"runtime-admin", "runtime", "", "org", "/v1/accounts/search", 401},
		{"no-token", "", "", "org", "/v1/accounts/search", 401},
		{"dashboard-activity", "manage", "", "org", "/v1/activity", 403},
		{"runtime-user", "runtime", "", "org", "/v1/activity", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := studioRequest("POST", tc.path, "{}")
			if tc.path == "/v1/activity" {
				r.Method = "GET"
			}
			r.Header.Set("Authorization", "Bearer "+tc.token)
			r.Header.Set("X-Organization-Id", tc.org)
			if tc.remove != "" {
				r.Header.Del(tc.remove)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			expect(t, w, tc.status, "")
		})
	}
	for _, org := range []string{"", "org", "other"} {
		r := httptest.NewRequest("GET", "/v1/activity", nil)
		r.Header.Set("Authorization", "Bearer runtime")
		r.Header.Set("X-Organization-Id", org)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		want := 200
		if org == "other" {
			want = 403
		}
		expect(t, w, want, "")
	}
}
func TestActivityContractCountsAllAcceptedWork(t *testing.T) {
	a, h := fixture(t)
	for i, state := range []string{"queued", "submitting", "running", "acceptance_unknown", "succeeded", "failed", "cancelled"} {
		_, err := a.Store.DB.Exec(`INSERT INTO calls(call_id,organization_id,idempotency_key,request_hash,domain_task_id,project_id,user_id,account_id,capability_id,model_id,speed,state,params_json,created_at) VALUES(?, 'org',?,'hash','task','project','user','default','cap','model','relax',?,'{}','now')`, fmt.Sprint(i), fmt.Sprint(i), state)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest("GET", "/v1/activity", nil)
	r.Header.Set("Authorization", "Bearer runtime")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	expect(t, w, 200, "")
	var v struct {
		Schema    int    `json:"schema_version"`
		Scope     string `json:"scope"`
		Active    int    `json:"active_count"`
		Submitted int    `json:"submitted_count"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if v.Schema != 1 || v.Scope != "installation" || v.Active != 4 || v.Submitted != 7 || v.Submitted < v.Active {
		t.Fatal(v)
	}
}
func TestStaticAllowlistAndRealAPIWiring(t *testing.T) {
	_, h := fixture(t)
	for _, path := range []string{"/", "/index.html", "/dashboard.js", "/dashboard.css"} {
		w := invoke(h, "GET", path, "")
		expect(t, w, 200, "")
		if w.Body.Len() == 0 || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal(path)
		}
		r := studioRequest("GET", path, "")
		r.Header.Del("Authorization")
		x := httptest.NewRecorder()
		h.ServeHTTP(x, r)
		expect(t, x, 401, "")
	}
	for _, path := range []string{"/../go.mod", "/%2e%2e/go.mod", "//index.html", "/static/", "/static/index.html", "/go.mod", "/accounts/default/profile", "/v1/unknown", "/dashboard.js/extra"} {
		expect(t, invoke(h, "GET", path, ""), 404, "")
	}
	script := invoke(h, "GET", "/dashboard.js", "").Body.String()
	for _, needed := range []string{"accounts/search", "desktop/close", "desktop/focus", "egress/probe", "models", "kind + " + `"/search"`, "expected_revision", "operation_id", "event.origin === location.origin", ROOTForTest} {
		if !strings.Contains(script, needed) {
			t.Fatal("missing wiring", needed)
		}
	}
	for _, fake := range []string{"m***@example.com", "203.0.113", "Math.random", "localStorage", "Authorization"} {
		if strings.Contains(script, fake) {
			t.Fatal("fixture or token in UI", fake)
		}
	}
}

const ROOTForTest = "#/apps/midjourney/"

func TestManagementResponseFieldsAndErrorMatrix(t *testing.T) {
	a, h := fixture(t)
	w := invoke(h, "GET", "/v1/accounts/default", "")
	expect(t, w, 200, "")
	var data map[string]any
	json.Unmarshal(w.Body.Bytes(), &data)
	account := data["account"].(map[string]any)
	for _, field := range []string{"account_id", "revision", "policy", "pause", "pause_reason", "slot_state", "cached", "proxy_url", "pending_count", "state_counts", "today_count"} {
		if _, ok := account[field]; !ok {
			t.Fatal(field)
		}
	}
	for _, tc := range []struct {
		method, path, body, code string
		status                   int
	}{
		{"GET", "/v1/accounts/missing", "", "ACCOUNT_NOT_FOUND", 404},
		{"PATCH", "/v1/accounts/default", `{}`, "INVALID_FIELD", 422},
		{"PATCH", "/v1/accounts/default", `{"operation_id":"bad","expected_revision":1,"label":"","priority":1}`, "INVALID_FIELD", 422},
		{"PUT", "/v1/accounts/default/credential", `{"operation_id":"proxy","expected_revision":1,"proxy_url":"http://user:secret@evil:1080"}`, "PROXY_NOT_ALLOWED", 422},
		{"PUT", "/v1/accounts/default/credential", `{"operation_id":"busy","expected_revision":1,"proxy_url":""}`, "ACCOUNT_BUSY", 409},
		{"PUT", "/v1/accounts/default/policy", `{"operation_id":"policy","expected_revision":1,"policy":{"min_submit_gap_seconds":1}}`, "INVALID_FIELD", 422},
		{"POST", "/v1/accounts/default/action", `{"operation_id":"action","expected_revision":1,"action":"explode"}`, "INVALID_FIELD", 422},
		{"POST", "/v1/accounts/default/takeover", `{"operation_id":"takeover","expected_revision":1,"action":"pause"}`, "INVALID_FIELD", 422},
		{"POST", "/v1/accounts/default/desktop/focus", `{"operation_id":"focus","expected_revision":1}`, "SLOT_NOT_RUNNING", 409},
		{"DELETE", "/v1/accounts/default", `{"operation_id":"archive","expected_revision":1}`, "ACCOUNT_BUSY", 409},
		{"POST", "/v1/calls/search", `{"limit":201}`, "INVALID_FIELD", 422},
		{"POST", "/v1/accounts/default/refresh", `{}`, "RESUME_CHECK_FAILED", 409},
	} {
		t.Run(tc.code+tc.path, func(t *testing.T) { expect(t, invoke(h, tc.method, tc.path, tc.body), tc.status, tc.code) })
	}
	a.MaxAccounts = 1
	expect(t, invoke(h, "POST", "/v1/accounts", `{"operation_id":"limit","label":"second","priority":1}`), 409, "ACCOUNT_LIMIT")
	a.MaxAccounts = 16
	a.MaxSlots = 1
	expect(t, invoke(h, "POST", "/v1/accounts", `{"operation_id":"slot","label":"second","priority":1,"enabled":true}`), 409, "SLOT_LIMIT")
}
func TestConcurrentCASAndExactReplay(t *testing.T) {
	a, h := fixture(t)
	body := `{"operation_id":"same","expected_revision":1,"label":"updated","enabled":true,"priority":1}`
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := invoke(h, "PATCH", "/v1/accounts/default", body)
			if w.Code != 200 {
				t.Error(w.Code, w.Body.String())
			}
		}()
	}
	wg.Wait()
	var audits int
	a.Store.DB.QueryRow("SELECT count(*) FROM audit_log WHERE action='update'").Scan(&audits)
	if audits != 1 {
		t.Fatal(audits)
	}
	expect(t, invoke(h, "PATCH", "/v1/accounts/default", strings.Replace(body, "updated", "different", 1)), 409, "IDEMPOTENCY_CONFLICT")
	expect(t, invoke(h, "PATCH", "/v1/accounts/default", strings.Replace(body, "same", "new", 1)), 409, "REVISION_CONFLICT")
}
func TestProxyFailureAndFocusDoNotLosePauseOrRevision(t *testing.T) {
	a, h := fixture(t)
	ctx := context.Background()
	if err := a.Store.PauseEvent(ctx, "default", "manual", true, false); err != nil {
		t.Fatal(err)
	}
	a.Probe = func(context.Context, string) (any, error) { return nil, fmt.Errorf("private upstream secret") }
	expect(t, invoke(h, "PUT", "/v1/accounts/default/credential", `{"operation_id":"proxy","expected_revision":2,"proxy_url":""}`), 503, "PROXY_UNAVAILABLE")
	var revision int
	a.Store.DB.QueryRow("SELECT revision FROM accounts WHERE id='default'").Scan(&revision)
	if revision != 2 {
		t.Fatal(revision)
	}
	a.Focus = desktop.New("")
	runs := 0
	a.Focus.Run = func(context.Context, string) (string, error) { runs++; return "", fmt.Errorf("DESKTOP_FOCUS_FAILED") }
	body := `{"operation_id":"focus","expected_revision":2,"pause_queue":true}`
	expect(t, invoke(h, "POST", "/v1/accounts/default/desktop/focus", body), 409, "DESKTOP_FOCUS_FAILED")
	a.Focus.Run = func(context.Context, string) (string, error) { runs++; return "focused mj-default windows=1", nil }
	w := invoke(h, "POST", "/v1/accounts/default/desktop/focus", body)
	expect(t, w, 200, "")
	again := invoke(h, "POST", "/v1/accounts/default/desktop/focus", body)
	expect(t, again, 200, "")
	if w.Body.String() != again.Body.String() || runs != 2 {
		t.Fatal("non-idempotent focus")
	}
	expect(t, invoke(h, "POST", "/v1/accounts/default/takeover", `{"operation_id":"end","expected_revision":3,"action":"end"}`), 200, "")
	w = invoke(h, "GET", "/v1/accounts/default", "")
	if !strings.Contains(w.Body.String(), `"manual"`) || strings.Contains(w.Body.String(), `"human_operating"`) {
		t.Fatal(w.Body.String())
	}
}
