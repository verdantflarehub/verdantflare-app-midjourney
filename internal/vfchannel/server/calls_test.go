package server

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func fixture(t *testing.T) *Service {
	t.Helper()
	db, e := store.Open(context.Background(), filepath.Join(t.TempDir(), "channel.db"), "org")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.DB.Close() })
	if _, e = db.DB.Exec(`UPDATE accounts SET cached_json='{"mj_user_id":"test","can_relax":true}'`); e != nil {
		t.Fatal(e)
	}
	return &Service{Store: db, Ready: func(string) bool { return true }, Admission: func(*store.Tx, Request) error { return nil }}
}
func request(key string) Request {
	return Request{Organization: "org", Project: "project", User: "user", Task: "task", Key: key, Capability: "mj.v8_2.generate", Model: "midjourney-v8.2", Parameters: map[string]any{"prompt": "test"}}
}
func TestIdempotencyBeforeAdmission(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	first, e := s.Submit(ctx, request("key"))
	if e != nil {
		t.Fatal(e)
	}
	s.Draining.Store(true)
	s.Admission = nil
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, e := s.Submit(ctx, request("key"))
			if e != nil || c.ID != first.ID || c.Account != first.Account {
				t.Error(c, e)
			}
		}()
	}
	wg.Wait()
	if _, e = s.Submit(ctx, request("new")); e == nil {
		t.Fatal("draining accepted")
	}
	changed := request("key")
	changed.Project = "different"
	if _, e = s.Submit(ctx, changed); e == nil {
		t.Fatal("conflict ignored")
	}
	var n int
	s.Store.DB.QueryRow("SELECT count(*) FROM calls").Scan(&n)
	if n != 1 {
		t.Fatal(n)
	}
}
func TestUnknownAcceptanceRecovery(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	c, e := s.Submit(ctx, request("key"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Claim(ctx, c.ID, time.Now()); e != nil {
		t.Fatal(e)
	}
	if e = s.Store.Recover(ctx); e != nil {
		t.Fatal(e)
	}
	c, e = s.Get(ctx, c.ID, false)
	if e != nil || c.State != "acceptance_unknown" || c.Accepted != nil {
		t.Fatal(c, e)
	}
	if _, e = s.Claim(ctx, c.ID, time.Now().Add(time.Hour)); e == nil {
		t.Fatal("unknown resubmitted")
	}
	if e = s.Store.CleanPrompts(ctx, time.Now().Add(365*24*time.Hour)); e != nil {
		t.Fatal(e)
	}
	var n int
	s.Store.DB.QueryRow("SELECT count(*) FROM prompt_vault").Scan(&n)
	if n != 1 {
		t.Fatal("unknown prompt expired")
	}
}
func TestWireAcceptedThreeValues(t *testing.T) {
	for _, v := range []string{"null", "true", "false"} {
		var accepted *bool
		if e := json.Unmarshal([]byte(v), &accepted); e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(Call{Schema: 1, Accepted: accepted})
		if e != nil {
			t.Fatal(e)
		}
		var obj map[string]json.RawMessage
		json.Unmarshal(b, &obj)
		if string(obj["accepted"]) != v || string(obj["schema_version"]) != "1" {
			t.Fatal(string(b))
		}
	}
}
func TestListenerAuthSeparation(t *testing.T) {
	a := Auth{Internal: "internal", Management: "studio", Runtime: "runtime", Organization: "org"}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, c := range []struct {
		management                            bool
		path, token, caller, user, permission string
		status                                int
	}{{false, "/v1/calls", "studio", "image-mcp", "", "", 401}, {true, "/v1/accounts/default", "internal", "studio", "user", "manage", 401}, {true, "/v1/accounts/default", "studio", "studio", "", "manage", 403}, {true, "/v1/activity", "studio", "studio", "user", "manage", 403}, {true, "/v1/activity", "runtime", "station-runtime", "", "", 204}, {false, "/v1/calls", "internal", "image-mcp", "", "", 204}} {
		r := httptest.NewRequest("GET", c.path, nil)
		r.Header.Set("Authorization", "Bearer "+c.token)
		r.Header.Set("X-Caller-Id", c.caller)
		r.Header.Set("X-Organization-Id", "org")
		r.Header.Set("X-User-Id", c.user)
		r.Header.Set("X-App-Permission", c.permission)
		w := httptest.NewRecorder()
		if c.management {
			a.Admin(ok).ServeHTTP(w, r)
		} else {
			a.Execution(ok).ServeHTTP(w, r)
		}
		if w.Code != c.status {
			t.Fatalf("%+v got %d", c, w.Code)
		}
	}
}
func TestV9ThinkingValidation(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	v9 := Request{Organization: "org", Project: "project", User: "user", Task: "task-v9", Key: "v9-think", Capability: "mj.v9.generate", Model: "midjourney-v9", Parameters: map[string]any{"prompt": "complex engine diagram", "raw": true, "hd": true, "thinking": true}}
	if _, e := s.Submit(ctx, v9); e != nil {
		t.Fatal("v9 thinking rejected:", e)
	}
	v82Think := Request{Organization: "org", Project: "project", User: "user", Task: "task-v82", Key: "v82-think", Capability: "mj.v8_2.generate", Model: "midjourney-v8.2", Parameters: map[string]any{"prompt": "test", "thinking": true}}
	if _, e := s.Submit(ctx, v82Think); e == nil {
		t.Fatal("thinking accepted on v8.2")
	}
}

func TestPromptsNeverExpireAfter24h(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	ctx := context.Background()

	// 1. Succeeded call
	okReq := request("keep-ok")
	okReq.Parameters["prompt"] = "永久保留成功任务完整提示词"
	okCall, err := s.Submit(ctx, okReq)
	if err != nil {
		t.Fatal(err)
	}
	w := &fakeWorker{}
	for i := 0; i < 2; i++ {
		if err = s.StepAccount(ctx, "default", w); err != nil {
			t.Fatal(err)
		}
	}

	// 2. Failed call
	failReq := request("keep-fail")
	failReq.Parameters["prompt"] = "永久保留失败任务完整提示词"
	failCall, err := s.Submit(ctx, failReq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Claim(ctx, failCall.ID, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = s.SubmissionResult(ctx, failCall.ID, "", 422, nil); err != nil {
		t.Fatal(err)
	}

	// Advance 365 days and run both CleanPrompts and CleanExpired.
	future := time.Now().Add(365 * 24 * time.Hour)
	if err = s.Store.CleanPrompts(ctx, future); err != nil {
		t.Fatal(err)
	}
	if err = s.CleanExpired(ctx, future); err != nil {
		t.Fatal(err)
	}

	for _, want := range []struct {
		id, prompt string
	}{
		{okCall.ID, "永久保留成功任务完整提示词"},
		{failCall.ID, "永久保留失败任务完整提示词"},
	} {
		var gotPrompt string
		var expiresAt *string
		if err = s.Store.DB.QueryRow("SELECT prompt, expires_at FROM prompt_vault WHERE call_id=?", want.id).Scan(&gotPrompt, &expiresAt); err != nil {
			t.Fatalf("prompt deleted for %s: %v", want.id, err)
		}
		if gotPrompt != want.prompt || expiresAt != nil {
			t.Fatalf("call %s prompt=%q expires_at=%v", want.id, gotPrompt, expiresAt)
		}
	}
}

func TestEditSourceAdmission(t *testing.T) {
	images, err := (&fakeWorker{}).Download(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		roles   []string
		wantErr bool
	}{
		{"source", []string{"source"}, false},
		{"source with reference", []string{"source", "image_prompt"}, false},
		{"reference only", []string{"image_prompt"}, true},
		{"duplicate source", []string{"source", "source"}, true},
		{"no input", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := request("edit")
			r.Capability = "mj.v8_2.edit"
			r.Parameters["speed"] = "fast"
			for i, role := range tc.roles {
				r.Inputs = append(r.Inputs, Input{Role: role, Ordinal: i, Bytes: images[0]})
			}
			if err := validate(r); (err != nil) != tc.wantErr {
				t.Fatalf("validate: %v", err)
			}
		})
	}
}

func TestSelectedEditAdmissionAndRestore(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	r := request("select")
	r.Capability = "mj.v8_2.inpaint"
	r.Parameters["mode"] = "inpaint"
	for i, role := range []string{"source", "mask", "image_prompt"} {
		var buf bytes.Buffer
		m := image.NewGray(image.Rect(0, 0, 2, 1))
		m.Pix[0] = byte(254 + i)
		if err := png.Encode(&buf, m); err != nil {
			t.Fatal(err)
		}
		r.Inputs = append(r.Inputs, Input{Role: role, Ordinal: i, MIME: "image/png", Bytes: buf.Bytes()})
	}
	ctx := context.Background()
	call, err := s.Submit(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := s.loadRequest(ctx, call.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = restored.ValidateEditSource(); err != nil {
		t.Fatal(err)
	}
	restored.Inputs[1].Role = "image_prompt"
	if restored.ValidateEditSource() == nil {
		t.Fatal("mask loss accepted")
	}
}
