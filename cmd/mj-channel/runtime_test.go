package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/slots"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type testBrowser struct {
	closed atomic.Bool
	number int
}

func (b *testBrowser) Close() error { b.closed.Store(true); return nil }

type inertWorker struct {
	polls   atomic.Int32
	submits atomic.Int32
}

func (w *inertWorker) Submit(context.Context, server.Request) (string, int, error) {
	w.submits.Add(1)
	return "job", 200, nil
}
func (w *inertWorker) Poll(context.Context, string) (string, error) {
	w.polls.Add(1)
	return "running", nil
}
func (w *inertWorker) Download(context.Context, string) ([][]byte, error) { return nil, nil }
func (w *inertWorker) VerifyJob(context.Context, string) error            { return nil }
func runtimeFixture(t *testing.T) *channelRuntime {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(context.Background(), filepath.Join(root, "db"), "org")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close() })
	m, err := slots.New(4, root, filepath.Join(root, "run"), func(context.Context, slots.Spec) (slots.Browser, error) { return &testBrowser{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	return &channelRuntime{service: &server.Service{Store: db, Root: root}, slots: m, retryDelays: []time.Duration{0, time.Millisecond}, pollInterval: time.Millisecond, healthInterval: time.Millisecond, supervisorInterval: time.Millisecond, launchStagger: time.Millisecond}
}
func TestHealthFailureClassification(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
	}{
		{nil, ""}, {context.Canceled, ""}, {&mjclient.AuthError{Reason: "expired"}, "authorization_required"},
		{&mjclient.APIError{Status: 401}, "authorization_required"}, {&mjclient.APIError{Status: 403}, "cloudflare_challenge"},
		{&mjclient.APIError{Status: 429}, "rate_limited"}, {&mjclient.APIError{Status: 503}, ""},
		{&healthFailure{"proxy_unavailable", errors.New("trace")}, "proxy_unavailable"}, {errors.New("browser disconnected"), "browser_unavailable"},
	} {
		if got := classifyHealth(tc.err); got != tc.reason {
			t.Fatalf("%v: %s != %s", tc.err, got, tc.reason)
		}
	}
}
func TestRuntimeCrashRebuildAndShutdown(t *testing.T) {
	r := runtimeFixture(t)
	var launches atomic.Int32
	first := &testBrowser{}
	m, err := slots.New(4, r.service.Root, filepath.Join(r.service.Root, "run"), func(context.Context, slots.Spec) (slots.Browser, error) {
		n := int(launches.Add(1))
		if n == 1 {
			first.number = n
			return first, nil
		}
		if !first.closed.Load() {
			t.Error("relaunch before close")
		}
		return &testBrowser{number: n}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.slots = m
	r.service.Ready = m.Ready
	w := &inertWorker{}
	r.makeWorker = func(slots.Browser) (server.Worker, error) { return w, nil }
	r.health = func(ctx context.Context, a store.Account, b slots.Browser) (map[string]any, error) {
		if b.(*testBrowser).number == 1 {
			return nil, errors.New("browser gone")
		}
		return map[string]any{"mj_user_id": "test", "can_relax": true}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err = r.service.Store.PauseEvent(ctx, "default", "human_operating", true, false); err != nil {
		t.Fatal(err)
	}
	r.start(ctx)
	deadline := time.After(3 * time.Second)
	for launches.Load() < 2 || !r.slots.Ready("default") {
		select {
		case <-deadline:
			t.Fatal("no crash rebuild")
		case <-time.After(time.Millisecond):
		}
	}
	shutdown, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err = r.close(shutdown); err != nil {
		t.Fatal(err)
	}
	if !r.service.Draining.Load() || r.slots.Ready("default") {
		t.Fatal("shutdown did not drain")
	}
	if err = r.service.Store.Write(context.Background(), func(tx *store.Tx) error {
		a, e := store.FindAccount(tx, "default")
		if e != nil {
			return e
		}
		if _, ok := a.Pause.Holds["human_operating"]; !ok {
			return fmt.Errorf("takeover cleared")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w.submits.Load() != 0 {
		t.Fatal("takeover submitted work")
	}
}
func TestRefreshPreservesIndependentBlocks(t *testing.T) {
	r := runtimeFixture(t)
	ctx := context.Background()
	for _, reason := range []string{"browser_unavailable", "proxy_unavailable", "authorization_required", "rate_limited"} {
		if err := r.service.Store.PauseEvent(ctx, "default", reason, false, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.service.Store.PauseEvent(ctx, "default", "manual", true, false); err != nil {
		t.Fatal(err)
	}
	r.health = func(context.Context, store.Account, slots.Browser) (map[string]any, error) {
		return map[string]any{"can_relax": true}, nil
	}
	if err := r.refresh(ctx, store.Account{ID: "default"}, &testBrowser{}); err != nil {
		t.Fatal(err)
	}
	if err := r.service.Store.Write(ctx, func(tx *store.Tx) error {
		a, e := store.FindAccount(tx, "default")
		if e != nil {
			return e
		}
		if len(a.Pause.Blocks) != 1 || len(a.Pause.Holds) != 1 || a.Pause.Reason() != "manual" {
			return fmt.Errorf("lost independent blocks: %v", a.Pause)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestProfileReclaimKeepsOtherAccountAndCallInputs(t *testing.T) {
	r := runtimeFixture(t)
	ctx := context.Background()
	spec, _ := r.slots.Spec("default", "", false)
	other, _ := r.slots.Spec("acct_00000001", "", false)
	input := filepath.Join(r.service.Root, "calls", "call_0000000000000000", "inputs")
	for _, dir := range []string{spec.Profile, spec.Venv, other.Profile, input} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.slots.Start(ctx, "default", "", false); err != nil {
		t.Fatal(err)
	}
	b, _ := r.slots.Client("default")
	if err := r.reclaim(store.Account{ID: "default", Archived: true}); err != nil {
		t.Fatal(err)
	}
	if !b.(*testBrowser).closed.Load() {
		t.Fatal("profile removed before close")
	}
	for _, dir := range []string{spec.Profile, spec.Venv} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("not removed", dir)
		}
	}
	for _, dir := range []string{other.Profile, input} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatal("unrelated data removed", err)
		}
	}
	if err := r.reclaim(store.Account{ID: "../outside", Archived: true}); err == nil {
		t.Fatal("unsafe path accepted")
	}
}
func TestRuntimeSerializesColdBoot(t *testing.T) {
	r := runtimeFixture(t)
	var inflight, peak atomic.Int32
	m, err := slots.New(4, r.service.Root, filepath.Join(r.service.Root, "run"), func(context.Context, slots.Spec) (slots.Browser, error) {
		cur := inflight.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		inflight.Add(-1)
		return &testBrowser{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r.slots = m
	r.health = func(context.Context, store.Account, slots.Browser) (map[string]any, error) {
		return map[string]any{"mj_user_id": "test", "can_relax": true}, nil
	}
	r.makeWorker = func(slots.Browser) (server.Worker, error) { return &inertWorker{}, nil }
	for _, id := range []string{"acct_11111111", "acct_22222222", "acct_33333333"} {
		if _, err := r.service.Store.DB.Exec(`INSERT INTO accounts(id,label,enabled,priority,policy_json,pause_json,throttle_json,cached_json,revision,created_at,updated_at) VALUES(?,?,1,100,'{}','{"holds":{},"blocks":{}}','{}','{}',1,'now','now')`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.start(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r.slots.Ready("default") && r.slots.Ready("acct_11111111") && r.slots.Ready("acct_22222222") && r.slots.Ready("acct_33333333") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	_ = r.close(context.Background())
	if peak.Load() != 1 {
		t.Fatalf("expected serialized cold boot (peak=1), got peak=%d", peak.Load())
	}
}
