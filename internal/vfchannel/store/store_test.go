package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, e := Open(context.Background(), filepath.Join(t.TempDir(), "channel.db"), "org-test")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.DB.Close() })
	return s
}
func TestBindingDefaultAndForeignKeys(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "channel.db")
	s, e := Open(ctx, path, "one")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Write(ctx, func(tx *Tx) error {
		_, e := tx.Exec("UPDATE accounts SET enabled=0,archived_at='archived' WHERE id='default'")
		return e
	}); e != nil {
		t.Fatal(e)
	}
	s.DB.Close()
	s, e = Open(ctx, path, "one")
	if e != nil {
		t.Fatal(e)
	}
	defer s.DB.Close()
	var count int
	s.DB.QueryRow("SELECT count(*) FROM accounts").Scan(&count)
	if count != 1 {
		t.Fatal(count)
	}
	if other, e := Open(ctx, path, "two"); e == nil {
		other.DB.Close()
		t.Fatal("binding changed")
	}
	if _, e = s.DB.Exec("INSERT INTO prompt_vault(call_id,prompt) VALUES('missing','private')"); e == nil {
		t.Fatal("foreign key disabled")
	}
}
func TestOperationDedupAndRollback(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	var runs atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, e := s.Operation(ctx, "op", "kind", "hash", func(tx *Tx) (json.RawMessage, error) { runs.Add(1); return json.RawMessage(`{"ok":true}`), nil })
			if e != nil || string(b) != `{"ok":true}` {
				t.Error(e, string(b))
			}
		}()
	}
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatal(runs.Load())
	}
	if _, e := s.Operation(ctx, "op", "kind", "different", nil); e == nil {
		t.Fatal("conflicting operation allowed")
	}
	e := s.Write(ctx, func(tx *Tx) error {
		if _, e := tx.Exec("UPDATE accounts SET label='changed'"); e != nil {
			return e
		}
		return errors.New("fault")
	})
	if e == nil {
		t.Fatal("fault not returned")
	}
	var label string
	s.DB.QueryRow("SELECT label FROM accounts WHERE id='default'").Scan(&label)
	if label == "changed" {
		t.Fatal("partial commit")
	}
}
func TestAtomicValidationQuota(t *testing.T) {
	s := testStore(t)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := s.Write(context.Background(), func(tx *Tx) error { return Quota(tx, "digest", "cap", 3) }); e == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 3 {
		t.Fatal(successes.Load())
	}
}
func TestConcurrentAccountSlotQuota(t *testing.T) {
	s := testStore(t)
	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := s.Write(context.Background(), func(tx *Tx) error { _, e := CreateAccount(tx, "new", "", true, 100, 2, 16); return e }); e == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal(successes.Load())
	}
}
