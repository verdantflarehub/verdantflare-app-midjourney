package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

const receiptID = "786ca9a7-380f-49bf-a3af-877d3ce97b1e"

type receiptPage struct {
	capturePage
	calls  int
	result string
}

func (p *receiptPage) Account(context.Context) (mjapi.Account, error) {
	return mjapi.Account{UserID: "test", CanRelax: true}, nil
}
func (p *receiptPage) Fetch(ctx context.Context, req mjclient.FetchReq) (mjclient.FetchRes, error) {
	if !strings.HasSuffix(req.URL, "/api/job-status") {
		p.calls++
		if _, err := p.capturePage.Fetch(ctx, req); err != nil {
			return mjclient.FetchRes{}, err
		}
		return mjclient.FetchRes{StatusCode: 200, Body: []byte(`{"success":[{"job_id":"` + receiptID + `","softban":true}],"failure":[]}`)}, nil
	}
	var query struct{ JobIDs []string }
	if json.Unmarshal(req.Body, &query) != nil || len(query.JobIDs) != 1 || query.JobIDs[0] != receiptID {
		return mjclient.FetchRes{}, fmt.Errorf("wrong status query")
	}
	return mjclient.FetchRes{StatusCode: 200, Body: []byte(p.result)}, nil
}

func TestEditReceiptTracksOriginalJob(t *testing.T) {
	for _, styles := range []int{0, 2} {
		t.Run(fmt.Sprintf("styles=%d", styles), func(t *testing.T) {
			p := &receiptPage{}
			w := Worker{Client: mjclient.NewWithConn(p, mjclient.Config{NoSubmitRetry: true})}
			r := server.Request{Capability: "mj.v8_2.edit", Model: "midjourney-v8.2", Parameters: map[string]any{"prompt": "refine rain texture", "speed": "relax", "ar": "16:9", "raw": true, "stylize": 40}, Inputs: []server.Input{{Role: "source"}}}
			if styles == 2 {
				r.Parameters["style_weights"] = []int{50, 50}
				r.Inputs = append(r.Inputs, server.Input{Role: "style", Ordinal: 1}, server.Input{Role: "style", Ordinal: 2})
			}
			id, code, err := w.Submit(t.Context(), r)
			if err != nil || code != 200 || id != receiptID || p.uploads != 1+styles {
				t.Fatalf("submit: %q %d %v uploads=%d", id, code, err, p.uploads)
			}
			p.result = `[{"id":"another","current_status":"completed"}]`
			if _, err := w.Poll(t.Context(), id); err == nil {
				t.Fatal("accepted unrelated job")
			}
			for status, want := range map[string]string{"queued": "running", "running": "running", "completed": "succeeded", "moderated": "moderated", "failed": "failed"} {
				p.result = fmt.Sprintf(`[{"id":%q,"current_status":%q}]`, id, status)
				if got, err := w.Poll(t.Context(), id); err != nil || got != want {
					t.Fatalf("%s: %s %v", status, got, err)
				}
				if status != "completed" {
					if _, err := w.Download(t.Context(), id); err == nil {
						t.Fatalf("downloaded %s", status)
					}
				}
			}
			if p.calls != 1 {
				t.Fatalf("submitted %d times", p.calls)
			}
		})
	}
}
