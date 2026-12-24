package mjclient

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ehmo/mj/internal/mjapi"
)

type modeProbe struct {
	rejectedSubmit
	body []byte
}

func (p *modeProbe) Fetch(_ context.Context, r FetchReq) (FetchRes, error) {
	p.fetches++
	p.body = r.Body
	return FetchRes{}, errors.New("offline transport")
}

func TestSubmitSpeedMapping(t *testing.T) {
	for _, tc := range []struct {
		label   string
		mode    mjapi.Mode
		want    string
		allowed bool
	}{
		{"relax", mjapi.ModeRelax, "relaxed", true},
		{"fast", mjapi.ModeFast, "fast", true},
		{"turbo", mjapi.ModeTurbo, "turbo", true},
		{"default", "", "fast", true},
		{"no-entitlement", mjapi.ModeRelax, "", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			probe := &modeProbe{}
			client := NewWithConn(probe, Config{NoSubmitRetry: true})
			client.acct = &mjapi.Account{UserID: "test", CanRelax: tc.allowed}
			_, err := client.Imagine(context.Background(), ImagineReq{Mode: tc.mode, Prompt: "Lighting only", Params: mjapi.Params{Version: "8.2", AR: "16:9", EditURL: "https://example.invalid/image.png"}})
			if !tc.allowed {
				if err == nil || !strings.Contains(err.Error(), "requires a plan") || probe.fetches != 0 {
					t.Fatalf("expected local rejection, got %v fetches=%d", err, probe.fetches)
				}
				return
			}
			var body struct {
				F                 struct{ Mode string }
				T, Prompt         string
				EditorPageRequest bool
			}
			if err := json.Unmarshal(probe.body, &body); err != nil {
				t.Fatal(err)
			}
			if probe.fetches != 1 || body.T != "edit_diffusion" || !body.EditorPageRequest || !strings.Contains(body.Prompt, "--edit ") || !strings.Contains(body.Prompt, "--ar 16:9") {
				t.Fatalf("bad edit envelope: %s", probe.body)
			}
			if body.F.Mode != tc.want {
				t.Errorf("f.mode=%q, want %q", body.F.Mode, tc.want)
			}
		})
	}
}
