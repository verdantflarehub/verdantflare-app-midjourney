package browser

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

func TestClassifySubmitError(t *testing.T) {
	t.Run("softban rejected explicitly", func(t *testing.T) {
		err := &mjapi.SubmitRejectedError{Kind: "softban", JobID: "6f2aee5a-8820-438c-8ebe-48104c7e8024"}
		status, submitErr := classifySubmitError("midjourney-v9", err)
		var rej *server.SubmitRejection
		if status != 422 || !errors.As(submitErr, &rej) || rej.Reason != server.ReasonPromptModerationRejected {
			t.Fatalf("want (422, %q), got (%d, %v)", server.ReasonPromptModerationRejected, status, submitErr)
		}
	})

	t.Run("failure array rejected explicitly", func(t *testing.T) {
		err := &mjapi.SubmitRejectedError{Kind: "failure", Message: `{"reason":"banned word"}`}
		status, submitErr := classifySubmitError("midjourney-v9", err)
		var rej *server.SubmitRejection
		if status != 422 || !errors.As(submitErr, &rej) || rej.Reason != server.ReasonProviderSubmitRejected {
			t.Fatalf("want (422, %q), got (%d, %v)", server.ReasonProviderSubmitRejected, status, submitErr)
		}
	})

	t.Run("api error preserves status", func(t *testing.T) {
		err := &mjclient.APIError{Status: 429, Path: "/api/submit-jobs", Body: "rate limited"}
		status, transportErr := classifySubmitError("midjourney-v9", err)
		if status != 429 || transportErr != nil {
			t.Fatalf("want (429, nil), got (%d, %v)", status, transportErr)
		}
	})

	t.Run("transport error remains uncertain", func(t *testing.T) {
		status, transportErr := classifySubmitError("midjourney-v9", io.EOF)
		if status != 0 || !errors.Is(transportErr, io.EOF) {
			t.Fatalf("want (0, EOF), got (%d, %v)", status, transportErr)
		}
	})
}

func TestWorkerLocalValidationRejectsWithoutTransportError(t *testing.T) {
	w := Worker{}
	job, status, err := w.Submit(context.Background(), server.Request{
		Capability: "mj.v9.unsupported",
		Model:      "midjourney-v9",
	})
	if job != "" || status != 422 || err != nil {
		t.Fatalf("unsupported capability: want (\"\", 422, nil), got (%q, %d, %v)", job, status, err)
	}

	badStylize := 9999
	job, status, err = w.Submit(context.Background(), server.Request{
		Capability: "mj.v9.generate",
		Model:      "midjourney-v9",
		Parameters: map[string]any{
			"prompt":  "test",
			"stylize": badStylize,
		},
	})
	if job != "" || status != 422 || err != nil {
		t.Fatalf("invalid params: want (\"\", 422, nil), got (%q, %d, %v)", job, status, err)
	}
}
