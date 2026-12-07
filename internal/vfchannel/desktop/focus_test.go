package desktop

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFocusValidationAndFailure(t *testing.T) {
	f := New("unused")
	calls := 0
	f.Run = func(context.Context, string) (string, error) { calls++; return "", errors.New("SLOT_NOT_RUNNING") }
	if e := f.Focus(context.Background(), "default;cmd", func(int) error { t.Fatal("commit called"); return nil }); e == nil || calls != 0 {
		t.Fatal("invalid id reached runner")
	}
	if e := f.Focus(context.Background(), "default", func(int) error { t.Fatal("failed focus committed"); return nil }); e == nil || e.Error() != "SLOT_NOT_RUNNING" {
		t.Fatal(e)
	}
}
func TestConcurrentFocusSerializesCommit(t *testing.T) {
	f := New("unused")
	var active atomic.Int32
	var commits atomic.Int32
	f.Run = func(context.Context, string) (string, error) {
		if active.Add(1) != 1 {
			t.Error("concurrent focus")
		}
		time.Sleep(time.Millisecond)
		return "focused mj-default windows=2", nil
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := f.Focus(context.Background(), "default", func(n int) error {
				if n != 2 {
					t.Error(n)
				}
				commits.Add(1)
				active.Add(-1)
				return nil
			}); e != nil {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	if commits.Load() != 10 {
		t.Fatal(commits.Load())
	}
}
