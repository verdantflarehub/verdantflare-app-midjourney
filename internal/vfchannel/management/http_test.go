package management

import (
	"context"
	"github.com/ehmo/mj/internal/vfchannel/proxy"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagementCASAndOperationReplay(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "db"), "org")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	changed := 0
	a := &API{Store: db, MaxSlots: 4, MaxAccounts: 16, Proxy: proxy.Policy{}, Changed: func(context.Context, string, string) error { changed++; return nil }}
	handler := a.Handler(server.Auth{Management: "manage", Organization: "org"})
	call := func(body string) int {
		r := httptest.NewRequest("PATCH", "/v1/accounts/default", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer manage")
		r.Header.Set("X-Station-Id", "station")
		r.Header.Set("X-Request-Id", "request")
		r.Header.Set("X-User-Id", "user")
		r.Header.Set("X-App-Permission", "manage")
		r.Header.Set("X-Organization-Id", "org")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	body := `{"operation_id":"update","expected_revision":1,"label":"name","enabled":true,"priority":1}`
	if got := call(body); got != http.StatusOK {
		t.Fatal(got)
	}
	if got := call(body); got != http.StatusOK {
		t.Fatal(got)
	}
	if changed != 1 {
		t.Fatal("side effect repeated", changed)
	}
	if got := call(strings.Replace(body, "update", "other", 1)); got != 409 {
		t.Fatal("stale CAS accepted", got)
	}
}
