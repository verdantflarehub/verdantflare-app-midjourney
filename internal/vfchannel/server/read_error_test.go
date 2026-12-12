package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// A missing call is a structured 404; a storage failure must not be reported
// as call_not_found, because Image MCP treats that 404 as proof of non-admission.
func TestReadCallDistinguishesMissingFromStorageFailure(t *testing.T) {
	s := fixture(t)
	h := s.Execution(Auth{Internal: "internal", Organization: "org"})
	get := func() (int, string) {
		r := httptest.NewRequest("GET", "/v1/calls/by-idempotency/imgtask-missing", nil)
		r.Header.Set("Authorization", "Bearer internal")
		r.Header.Set("X-Caller-Id", "image-mcp")
		r.Header.Set("X-Organization-Id", "org")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var body struct {
			Error struct{ Code string } `json:"error"`
		}
		json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body.Error.Code
	}
	if code, reason := get(); code != 404 || reason != "call_not_found" {
		t.Fatalf("missing call: got %d %q", code, reason)
	}
	s.Store.DB.Close()
	if code, reason := get(); code == 404 || reason == "call_not_found" {
		t.Fatalf("storage failure reported as missing: %d %q", code, reason)
	}
}
