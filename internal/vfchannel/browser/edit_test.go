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

// Capture the actual submit-jobs envelope without a browser or GPU time.
type capturePage struct {
	uploads        int
	prompt         string
	images, styles int
}

func (*capturePage) Close() error { return nil }
func (*capturePage) Account(context.Context) (mjapi.Account, error) {
	return mjapi.Account{UserID: "test"}, nil
}
func (p *capturePage) Eval(context.Context, string, ...any) (json.RawMessage, error) {
	p.uploads++
	return json.Marshal(map[string]any{"status": 200, "shortUrl": fmt.Sprintf("https://example.org/%d", p.uploads)})
}
func (p *capturePage) Fetch(_ context.Context, req mjclient.FetchReq) (mjclient.FetchRes, error) {
	if !strings.HasSuffix(req.URL, "/api/submit-jobs") {
		return mjclient.FetchRes{}, fmt.Errorf("unexpected request %s", req.URL)
	}
	var body struct {
		Prompt   string
		Metadata struct{ ImagePrompts, ImageReferences int }
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return mjclient.FetchRes{}, err
	}
	p.prompt, p.images, p.styles = body.Prompt, body.Metadata.ImagePrompts, body.Metadata.ImageReferences
	return mjclient.FetchRes{StatusCode: 200, Body: []byte(`{"success":[{"job_id":"786ca9a7-380f-49bf-a3af-877d3ce97b1e"}]}`)}, nil
}

func TestSubmitImageRoles(t *testing.T) {
	for _, tc := range []struct {
		name, capability, model, text string
		roles                         []string
		want                          string
		images, styles                int
	}{
		{"light only", "mj.v8_2.edit", "midjourney-v8.2", "给加一些丁达尔光", []string{"source"}, "给加一些丁达尔光 --ar 16:9 --edit https://example.org/1 --v 8.2 --hd", 0, 0},
		{"mixed", "mj.v8_2.edit", "midjourney-v8.2", "保持@底图和@图片1 参考@图片2", []string{"source", "image_prompt", "style"}, "保持底图和底图 参考https://example.org/2 --ar 16:9 --edit https://example.org/1 --v 8.2 --sref https://example.org/3::20 --hd", 1, 1},
		{"source after reference", "mj.v8_2.edit", "midjourney-v8.2", "照亮@底图", []string{"image_prompt", "source"}, "https://example.org/1 照亮底图 --ar 16:9 --edit https://example.org/2 --v 8.2 --hd", 1, 0},
		{"niji", "mj.niji_8.edit", "midjourney-niji-8", "edit", []string{"source", "image_prompt"}, "https://example.org/2 edit --ar 16:9 --edit https://example.org/1 --niji 8", 1, 0},
		{"generate", "mj.v8_2.generate", "midjourney-v8.2", "draw", []string{"image_prompt"}, "https://example.org/1 draw --ar 16:9 --v 8.2 --hd", 1, 0},
		{"text", "mj.v9.generate", "midjourney-v9", "draw", nil, "draw --ar 16:9 --v 9 --hd", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := &capturePage{}
			w := Worker{Client: mjclient.NewWithConn(page, mjclient.Config{})}
			r := server.Request{Capability: tc.capability, Model: tc.model, Parameters: map[string]any{"prompt": tc.text, "ar": "16:9", "speed": "fast", "hd": tc.model != "midjourney-niji-8"}}
			for i, role := range tc.roles {
				r.Inputs = append(r.Inputs, server.Input{Role: role, Ordinal: i})
				if role == "style" {
					r.Parameters["style_weights"] = []int{20}
				}
			}
			_, status, err := w.Submit(context.Background(), r)
			if status != 200 || err != nil || page.prompt != tc.want || page.images != tc.images || page.styles != tc.styles || page.uploads != len(tc.roles) {
				t.Fatalf("status=%d err=%v prompt=%q images=%d styles=%d uploads=%d", status, err, page.prompt, page.images, page.styles, page.uploads)
			}
		})
	}
}

func TestEditRequiresOneSourceBeforeUpload(t *testing.T) {
	for _, inputs := range [][]server.Input{nil, {{Role: "image_prompt"}}, {{Role: "source"}, {Role: "source", Ordinal: 1}}} {
		r := server.Request{Model: "midjourney-v8.2", Capability: "mj.v8_2.edit", Parameters: map[string]any{"prompt": "light"}, Inputs: inputs}
		_, status, err := (Worker{}).Submit(context.Background(), r)
		if status != 422 || err != nil {
			t.Fatalf("inputs=%v status=%d err=%v", inputs, status, err)
		}
	}
}
