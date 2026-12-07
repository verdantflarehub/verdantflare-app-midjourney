package slots

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeBrowser struct{ closed atomic.Bool }

func (b *fakeBrowser) Close() error { b.closed.Store(true); return nil }
func TestConcurrentSlotLimit(t *testing.T) {
	m, e := New(4, t.TempDir(), t.TempDir(), func(context.Context, Spec) (Browser, error) { return &fakeBrowser{}, nil })
	if e != nil {
		t.Fatal(e)
	}
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if e := m.Start(context.Background(), fmt.Sprintf("acct_%08x", i), "proxy", false); e == nil {
				successes.Add(1)
			} else if e.Error() != "slot_limit" {
				t.Error(e)
			}
		}(i)
	}
	wg.Wait()
	if successes.Load() != 4 {
		t.Fatal(successes.Load())
	}
	if _, e := New(7, "", "", nil); e == nil {
		t.Fatal("limit 7 allowed")
	}
}
func TestSlotIsolationReadonlyAndStop(t *testing.T) {
	m, _ := New(4, t.TempDir(), t.TempDir(), func(context.Context, Spec) (Browser, error) { return &fakeBrowser{}, nil })
	a, _ := m.Spec("default", "proxy-a", false)
	b, _ := m.Spec("acct_00000001", "proxy-b", true)
	if a.Profile == b.Profile || a.Venv == b.Venv || a.Fingerprint == b.Fingerprint || a.Class == b.Class {
		t.Fatal("shared slot path")
	}
	if e := m.Start(context.Background(), a.ID, a.Proxy, false); e != nil {
		t.Fatal(e)
	}
	if e := m.Start(context.Background(), b.ID, b.Proxy, true); e != nil {
		t.Fatal(e)
	}
	if !m.Ready(a.ID) || m.Ready(b.ID) || m.State(b.ID) != "readonly" {
		t.Fatal("readonly submits")
	}
	bc, _ := m.Client(b.ID)
	m.Stop(a.ID)
	if bc.(*fakeBrowser).closed.Load() {
		t.Fatal("other browser stopped")
	}
	m.Shutdown(context.Background())
	if !bc.(*fakeBrowser).closed.Load() {
		t.Fatal("shutdown missed browser")
	}
}

// A concurrent startup may still own its Profile even before publishing Client.
func TestStopWaitsForInflightLaunchAndClose(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	b := &fakeBrowser{}
	m, _ := New(4, t.TempDir(), t.TempDir(), func(context.Context, Spec) (Browser, error) { close(entered); <-release; return b, nil })
	started := make(chan error, 1)
	go func() { started <- m.Start(context.Background(), "default", "", false) }()
	<-entered
	stopped := make(chan error, 1)
	go func() { stopped <- m.Stop("default") }()
	for m.State("default") != "stopping" {
		time.Sleep(time.Millisecond)
	}
	if err := m.Start(context.Background(), "default", "", false); err == nil {
		t.Fatal("started while stopping")
	}
	select {
	case <-stopped:
		t.Fatal("stop returned before launcher")
	default:
	}
	close(release)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if err := <-started; err == nil {
		t.Fatal("cancelled launch reported ready")
	}
	if !b.closed.Load() {
		t.Fatal("late browser leaked")
	}
}
