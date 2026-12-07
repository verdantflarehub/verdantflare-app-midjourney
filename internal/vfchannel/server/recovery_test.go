package server

import (
	"context"
	"errors"
	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"testing"
	"time"
)

func TestResultCrashBoundariesNeverSubmit(t *testing.T) {
	for _, boundary := range []string{"partial", "partial_manifest", "rename_image", "manifest"} {
		t.Run(boundary, func(t *testing.T) {
			s := fixture(t)
			s.Root = t.TempDir()
			ctx := context.Background()
			w := &fakeWorker{}
			c, err := s.Submit(ctx, request("fault"))
			if err != nil {
				t.Fatal(err)
			}
			if err = s.StepAccount(ctx, "default", w); err != nil {
				t.Fatal(err)
			}
			c, err = s.Get(ctx, c.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			images, _ := w.Download(ctx, c.Job)
			w.downloads.Store(0)
			err = media.Persist(s.Root, c.ID, c.Job, images, func(at string) error {
				if at == boundary {
					return errors.New("crash")
				}
				return nil
			}, func(media.Manifest) error { t.Fatal("unexpected commit"); return nil })
			if err == nil {
				t.Fatal("fault missed")
			}
			if err = s.RestoreOutputs(ctx); err != nil {
				t.Fatal(err)
			}
			if err = s.StepAccount(ctx, "default", w); err != nil {
				t.Fatal(err)
			}
			c, err = s.Get(ctx, c.ID, false)
			if err != nil || c.State != "succeeded" || w.submits.Load() != 1 {
				t.Fatal(c, err)
			}
			if boundary == "manifest" && w.downloads.Load() != 0 {
				t.Fatal("complete manifest redownloaded")
			}
		})
	}
}
func TestReassignOnlyUnpinnedQueued(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	var b store.Account
	if err := s.Store.Write(ctx, func(tx *store.Tx) error {
		var err error
		b, err = store.CreateAccount(tx, "B", "", true, 200, 4, 16)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE accounts SET cached_json='{"mj_user_id":"b","can_relax":true}' WHERE id=?`, b.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	free, err := s.Submit(ctx, request("free"))
	if err != nil {
		t.Fatal(err)
	}
	pinned := request("pinned")
	id := "default"
	pinned.Account = &id
	pin, err := s.Submit(ctx, pinned)
	if err != nil {
		t.Fatal(err)
	}
	running := request("running")
	running.Account = &id
	run, err := s.Submit(ctx, running)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Claim(ctx, run.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = s.Store.PauseEvent(ctx, "default", "human_operating", true, false); err != nil {
		t.Fatal(err)
	}
	if err = s.ReassignQueued(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, account string }{{free.ID, b.ID}, {pin.ID, "default"}, {run.ID, "default"}} {
		c, err := s.Get(ctx, tc.id, false)
		if err != nil || c.Account != tc.account {
			t.Fatal(c, err)
		}
	}
}
func TestExpiredResultsAndMissingUnrecoverable(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	ctx := context.Background()
	w := &fakeWorker{}
	c, err := s.Submit(ctx, request("expire"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = s.StepAccount(ctx, "default", w); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.CleanExpired(ctx, time.Now().Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = s.RestoreOutputs(ctx); err != nil {
		t.Fatal(err)
	}
	c, err = s.Get(ctx, c.ID, false)
	if err != nil || c.State != "succeeded" || c.Reason != "output_expired" || w.submits.Load() != 1 {
		t.Fatal(c, err)
	}
}
