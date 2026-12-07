package server

import (
	"context"
	"github.com/ehmo/mj/internal/vfchannel/media"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type blockedDownload struct {
	fakeWorker
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockedDownload) Download(ctx context.Context, id string) ([][]byte, error) {
	w.once.Do(func() { close(w.entered) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-w.release:
	}
	return w.fakeWorker.Download(ctx, id)
}
func TestLiveRecoveryAndCleanupExcludeDownload(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	ctx := context.Background()
	w := &blockedDownload{entered: make(chan struct{}), release: make(chan struct{})}
	c, err := s.Submit(ctx, request("race"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.StepAccount(ctx, "default", w); err != nil {
		t.Fatal(err)
	}
	steps := make(chan error, 2)
	go func() { steps <- s.StepAccount(ctx, "default", w) }()
	<-w.entered
	restore := make(chan error, 1)
	go func() { restore <- s.RestoreOutputs(ctx) }()
	clean := make(chan error, 1)
	go func() { clean <- s.CleanExpired(ctx, time.Now()) }()
	go func() { steps <- s.StepAccount(ctx, "default", w) }()
	select {
	case e := <-restore:
		t.Fatalf("recovery overlapped active writer: %v", e)
	case <-time.After(20 * time.Millisecond):
	}
	close(w.release)
	for i := 0; i < 2; i++ {
		if err = <-steps; err != nil {
			t.Fatal(err)
		}
	}
	if err = <-restore; err != nil {
		t.Fatal(err)
	}
	if err = <-clean; err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, c.ID, false)
	if err != nil || got.State != "succeeded" || len(got.Outputs) != 4 || w.submits.Load() != 1 || w.downloads.Load() != 1 {
		t.Fatal(got, err, w.submits.Load(), w.downloads.Load())
	}
}
func TestOrphanInputsCleanWithoutDeletingOwnedInputs(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	ctx := context.Background()
	images, _ := (&fakeWorker{}).Download(ctx, "")
	req := request("inputs")
	req.Inputs = []Input{{Role: "source", Ordinal: 0, Bytes: images[0], MIME: "image/png"}}
	c, err := s.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	orphan := "call_0123456789abcdef"
	name, _, err := media.PersistInput(s.Root, orphan, "source", 0, images[0])
	if err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(s.Root, "calls", c.ID, "inputs", "mask_0.png.partial")
	if err = os.WriteFile(partial, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.CleanExpired(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{partial, filepath.Join(s.Root, "calls", orphan, "inputs", name)} {
		if _, err = os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("orphan retained", path)
		}
	}
	loaded, err := s.loadRequest(ctx, c.ID)
	if err != nil || len(loaded.Inputs) != 1 {
		t.Fatal("owned input removed", err)
	}
}

func TestConfiguredDefaultSpeedAndIdempotency(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	s.Estimate = func(Request) (string, string) { return "1", "" }
	if _, err := s.Store.DB.Exec(`UPDATE accounts SET policy_json='{"min_submit_gap_seconds":12,"max_inflight_jobs":1,"default_speed":"fast"}'`); err != nil {
		t.Fatal(err)
	}
	original := request("default-speed")
	c, err := s.Submit(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := original.Parameters["speed"]; exists {
		t.Fatal("mutated caller request")
	}
	loaded, err := s.loadRequest(ctx, c.ID)
	if err != nil || loaded.Parameters["speed"] != "fast" {
		t.Fatal(loaded, err)
	}
	if _, err = s.Store.DB.Exec(`UPDATE accounts SET policy_json='{"min_submit_gap_seconds":12,"max_inflight_jobs":1,"default_speed":"relax"}'`); err != nil {
		t.Fatal(err)
	}
	repeated, err := s.Submit(ctx, original)
	if err != nil || repeated.ID != c.ID {
		t.Fatal("replay changed after policy update", err)
	}
}
