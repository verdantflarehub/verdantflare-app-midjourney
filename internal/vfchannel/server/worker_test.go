package server

import (
	"bytes"
	"context"
	"errors"
	"github.com/ehmo/mj/internal/vfchannel/media"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type fakeWorker struct {
	submits   atomic.Int32
	downloads atomic.Int32
	status    int
	err       error
}

func (w *fakeWorker) Submit(context.Context, Request) (string, int, error) {
	w.submits.Add(1)
	if w.err != nil {
		return "", w.status, w.err
	}
	if w.status >= 400 {
		return "", w.status, nil
	}
	return "job", 200, nil
}
func (w *fakeWorker) Poll(context.Context, string) (string, error) { return "succeeded", nil }
func (w *fakeWorker) Download(context.Context, string) ([][]byte, error) {
	w.downloads.Add(1)
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	return [][]byte{b.Bytes(), b.Bytes(), b.Bytes(), b.Bytes()}, nil
}
func TestV9ImageWeight(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	r := Request{Model: "midjourney-v9", Capability: "mj.v9.generate", Parameters: map[string]any{"prompt": "portrait", "speed": "relax"}, Inputs: []Input{{Role: "image_prompt", Bytes: b.Bytes()}}}
	for _, iw := range []float64{0, 1.25, 3} {
		r.Parameters["iw"] = iw
		if err := validate(r); err != nil {
			t.Fatalf("iw=%v: %v", iw, err)
		}
	}
	for _, iw := range []any{-1, 3.01, true, "3"} {
		r.Parameters["iw"] = iw
		if validate(r) == nil {
			t.Fatalf("accepted iw=%v", iw)
		}
	}
	r.Parameters["iw"] = 3
	r.Inputs = nil
	if validate(r) == nil {
		t.Fatal("accepted iw without image prompt")
	}
}

func (w *fakeWorker) VerifyJob(context.Context, string) error { return nil }

type terminalWorker struct {
	fakeWorker
	state string
}

func (w *terminalWorker) Poll(context.Context, string) (string, error) { return w.state, nil }

func TestAcceptedJobFailure(t *testing.T) {
	for terminal, reason := range map[string]string{"moderated": ReasonPromptModerationRejected, "failed": "provider_failed"} {
		t.Run(terminal, func(t *testing.T) {
			s := fixture(t)
			s.Root = t.TempDir()
			w := &terminalWorker{state: terminal}
			ctx := t.Context()
			c, err := s.Submit(ctx, request(terminal))
			if err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if err := s.StepAccount(ctx, "default", w); err != nil {
					t.Fatal(err)
				}
			}
			c, err = s.Get(ctx, c.ID, false)
			if err != nil || c.State != "failed" || c.Reason != reason || c.Job != "job" || c.Accepted == nil || !*c.Accepted || w.submits.Load() != 1 || w.downloads.Load() != 0 {
				t.Fatal(c, err)
			}
		})
	}
}

func TestWorkerDurableResultAndRecovery(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	ctx := context.Background()
	w := &fakeWorker{}
	c, err := s.Submit(ctx, request("worker"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err = s.StepAccount(ctx, "default", w); err != nil {
			t.Fatal(err)
		}
	}
	c, err = s.Get(ctx, c.ID, false)
	if err != nil || c.State != "succeeded" || len(c.Outputs) != 4 {
		t.Fatal(c, err)
	}
	dir, _ := media.Dir(s.Root, c.ID)
	if err = os.Remove(filepath.Join(dir, "1.png")); err != nil {
		t.Fatal(err)
	}
	if err = s.RestoreOutputs(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.StepAccount(ctx, "default", w); err != nil {
		t.Fatal(err)
	}
	c, err = s.Get(ctx, c.ID, false)
	if err != nil || c.State != "succeeded" || w.submits.Load() != 1 || w.downloads.Load() != 2 {
		t.Fatal(c, err, w.submits.Load(), w.downloads.Load())
	}
}
func TestWorkerUnknownNeverResubmits(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	ctx := context.Background()
	w := &fakeWorker{err: errors.New("connection lost")}
	c, err := s.Submit(ctx, request("unknown"))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.StepAccount(ctx, "default", w); err != nil {
		t.Fatal(err)
	}
	if err = s.Store.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.StepAccount(ctx, "default", w); err != nil {
		t.Fatal(err)
	}
	c, err = s.Get(ctx, c.ID, false)
	if err != nil || c.State != "acceptance_unknown" || c.Accepted != nil || w.submits.Load() != 1 {
		t.Fatal(c, err)
	}
}
func TestClaimRefusesReassignedAccount(t *testing.T) {
	s := fixture(t)
	ctx := context.Background()
	c, err := s.Submit(ctx, request("claim"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.claimAccount(ctx, c.ID, "acct_12345678", time.Now()); err == nil {
		t.Fatal("foreign account claimed")
	}
	c, err = s.Get(ctx, c.ID, false)
	if err != nil || c.State != "queued" {
		t.Fatal(c, err)
	}
}
func TestInputsBelongToCall(t *testing.T) {
	s := fixture(t)
	s.Root = t.TempDir()
	ctx := context.Background()
	w := &fakeWorker{}
	images, _ := w.Download(ctx, "")
	r := request("inputs")
	r.Inputs = []Input{{Role: "source", Ordinal: 0, Bytes: images[0]}}
	c, err := s.Submit(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := s.loadRequest(ctx, c.ID)
	if err != nil || len(restored.Inputs) != 1 || !bytes.Equal(restored.Inputs[0].Bytes, images[0]) {
		t.Fatal(restored, err)
	}
	if _, err = os.Stat(filepath.Join(s.Root, "accounts", "default", "inputs")); !os.IsNotExist(err) {
		t.Fatal("input stored under account")
	}
}
func TestWorkerExplicitRejectDoesNotBlockAccount(t *testing.T) {
	cases := []struct {
		name       string
		submitErr  error
		wantReason string
	}{
		{name: "local", submitErr: &SubmitRejection{Reason: ReasonLocalValidationRejected}, wantReason: ReasonLocalValidationRejected},
		{name: "generic-422", submitErr: nil, wantReason: ReasonSubmitRejected},
		{name: "prompt-moderation", submitErr: &SubmitRejection{Reason: ReasonPromptModerationRejected}, wantReason: ReasonPromptModerationRejected},
		{name: "provider-failure", submitErr: &SubmitRejection{Reason: ReasonProviderSubmitRejected}, wantReason: ReasonProviderSubmitRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := fixture(t)
			s.Root = t.TempDir()
			ctx := context.Background()
			rejectWorker := &fakeWorker{status: 422, err: tc.submitErr}
			c, err := s.Submit(ctx, request(tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if err = s.StepAccount(ctx, "default", rejectWorker); err != nil {
				t.Fatal(err)
			}
			c, err = s.Get(ctx, c.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			if c.State != "failed" || c.Reason != tc.wantReason || c.Accepted == nil || *c.Accepted {
				t.Fatalf("expected failed/%s/accepted=false, got %+v", tc.wantReason, c)
			}
			// Verify default account was NOT paused with submission_unknown.
			var pauseJSON string
			if err = s.Store.DB.QueryRowContext(ctx, "SELECT pause_json FROM accounts WHERE id='default'").Scan(&pauseJSON); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains([]byte(pauseJSON), []byte("submission_unknown")) {
				t.Fatalf("account should not be blocked with submission_unknown after explicit 422 reject: %s", pauseJSON)
			}
		})
	}
}

func TestWorkerUncertainSubmitNeverResubmits(t *testing.T) {
	for _, w := range []*fakeWorker{{status: 408}, {status: 503}, {err: errors.New("connection lost")}} {
		s := fixture(t)
		s.Root = t.TempDir()
		ctx := t.Context()
		c, err := s.Submit(ctx, request("uncertain"))
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err = s.StepAccount(ctx, "default", w); err != nil {
				t.Fatal(err)
			}
		}
		c, err = s.Get(ctx, c.ID, false)
		if err != nil || c.State != "acceptance_unknown" || c.Accepted != nil || c.Reason != "submit_unknown" || w.submits.Load() != 1 {
			t.Fatalf("status=%d calls=%d result=%+v err=%v", w.status, w.submits.Load(), c, err)
		}
	}
}
