package browser

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

func TestClassifySubmitError(t *testing.T) {
	t.Run("softban rejected explicitly", func(t *testing.T) {
		err := &mjapi.SubmitRejectedError{Kind: "softban", JobID: "6f2aee5a-8820-438c-8ebe-48104c7e8024"}
		status, submitErr := classifySubmitError(err)
		var rej *server.SubmitRejection
		if status != 422 || !errors.As(submitErr, &rej) || rej.Reason != server.ReasonPromptModerationRejected {
			t.Fatalf("want (422, %q), got (%d, %v)", server.ReasonPromptModerationRejected, status, submitErr)
		}
	})

	t.Run("failure array rejected explicitly", func(t *testing.T) {
		err := &mjapi.SubmitRejectedError{Kind: "failure", Message: `{"reason":"banned word"}`}
		status, submitErr := classifySubmitError(err)
		var rej *server.SubmitRejection
		if status != 422 || !errors.As(submitErr, &rej) || rej.Reason != server.ReasonProviderSubmitRejected {
			t.Fatalf("want (422, %q), got (%d, %v)", server.ReasonProviderSubmitRejected, status, submitErr)
		}
	})

	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	for _, code := range []int{401, 403, 422, 429, 408, 503} {
		api := &mjclient.APIError{Status: code, Path: "/api/submit-jobs", Body: "secret-marker"}
		status, err := classifySubmitError(api)
		var rej *server.SubmitRejection
		if status != code {
			t.Fatalf("status=%d want %d", status, code)
		}
		if code == 408 || code >= 500 {
			if !errors.Is(err, api) || errors.As(err, &rej) {
				t.Fatalf("expected uncertainty for %d", code)
			}
		} else if !errors.As(err, &rej) || rej.Reason != server.ReasonProviderSubmitRejected {
			t.Fatalf("expected provider rejection for %d", code)
		}
	}
	classifySubmitError(&mjapi.SubmitRejectedError{Kind: "failure", Message: "secret-marker"})
	classifySubmitError(&mjapi.SubmitRejectedError{Kind: "softban", JobID: "secret-marker"})
	classifySubmitError(errors.New("secret-marker"))
	if _, err := classifySubmitError(&mjclient.APIError{Path: "/api/firebase-login?secret-marker", Status: 401}); !errors.As(err, new(*mjclient.APIError)) {
		t.Fatal("login error treated as submit rejection")
	}
	if logs.Len() == 0 || bytes.Contains(logs.Bytes(), []byte("secret-marker")) {
		t.Fatal("unsafe or missing submit diagnostics")
	}

	t.Run("transport error remains uncertain", func(t *testing.T) {
		status, transportErr := classifySubmitError(io.EOF)
		if status != 0 || !errors.Is(transportErr, io.EOF) {
			t.Fatalf("want (0, EOF), got (%d, %v)", status, transportErr)
		}
	})
}

func TestWorkerLocalValidationRejectsWithoutTransportError(t *testing.T) {
	w := Worker{}
	var rej *server.SubmitRejection
	job, status, err := w.Submit(context.Background(), server.Request{
		Capability: "mj.v9.unsupported",
		Model:      "midjourney-v9",
	})
	if job != "" || status != 422 || !errors.As(err, &rej) || rej.Reason != server.ReasonLocalValidationRejected {
		t.Fatalf("unsupported capability: want (\"\", 422, local rejection), got (%q, %d, %v)", job, status, err)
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
	if job != "" || status != 422 || !errors.As(err, &rej) || rej.Reason != server.ReasonLocalValidationRejected {
		t.Fatalf("invalid params: want (\"\", 422, local rejection), got (%q, %d, %v)", job, status, err)
	}
}

type submitPage struct {
	capturePage
	calls  int
	status int
	body   string
}

func (p *submitPage) Account(context.Context) (mjapi.Account, error) {
	return mjapi.Account{UserID: "test", CanRelax: true}, nil
}

func TestV9RelaxWithoutEntitlement(t *testing.T) {
	page := &capturePage{}
	worker := Worker{Client: mjclient.NewWithConn(page, mjclient.Config{NoSubmitRetry: true})}
	_, code, err := worker.Submit(t.Context(), server.Request{Capability: "mj.v9.generate", Model: "midjourney-v9", Parameters: map[string]any{"speed": "relax", "prompt": "test"}})
	var rej *server.SubmitRejection
	if code != 422 || !errors.As(err, &rej) || rej.Reason != server.ReasonLocalValidationRejected || page.verb != "" {
		t.Fatal("relax entitlement must be checked before submission")
	}
}

func (p *submitPage) Fetch(ctx context.Context, req mjclient.FetchReq) (mjclient.FetchRes, error) {
	p.calls++
	if _, err := p.capturePage.Fetch(ctx, req); err != nil {
		return mjclient.FetchRes{}, err
	}
	return mjclient.FetchRes{StatusCode: p.status, Body: []byte(p.body)}, nil
}

func TestV9SubmitReceipt(t *testing.T) {
	for _, tc := range []struct {
		length, status int
		relax          bool
		body, reason   string
	}{
		{4530, 422, true, "private-marker", server.ReasonProviderSubmitRejected},
		{1695, 408, true, "private-marker", ""},
		{914, 503, true, "private-marker", ""},
		{644, 200, true, "{}", ""},
		{1932, 200, false, `{"success":[{"softban":true,"job_id":"private-marker"}]}`, server.ReasonPromptModerationRejected},
		{1213, 200, false, `{"failure":[{"reason":"private-marker"}]}`, server.ReasonProviderSubmitRejected},
	} {
		page := &submitPage{status: tc.status, body: tc.body}
		worker := Worker{Client: mjclient.NewWithConn(page, mjclient.Config{NoSubmitRetry: true})}
		params := map[string]any{"prompt": strings.Repeat("a", tc.length), "ar": "16:9", "raw": true, "stylize": 250}
		if tc.relax {
			params["speed"] = "relax"
			params["no"] = strings.Repeat("b", 227)
		}
		job, status, err := worker.Submit(t.Context(), server.Request{Capability: "mj.v9.generate", Model: "midjourney-v9", Parameters: params})
		var rejection *server.SubmitRejection
		if page.calls != 1 || job != "" || err == nil {
			t.Fatalf("length=%d calls=%d status=%d", tc.length, page.calls, status)
		}
		if tc.reason == "" {
			if errors.As(err, &rejection) {
				t.Fatalf("uncertain response classified as rejection at length %d", tc.length)
			}
		} else if status != 422 || !errors.As(err, &rejection) || rejection.Reason != tc.reason {
			t.Fatalf("unexpected rejection at length %d", tc.length)
		}
	}
}
