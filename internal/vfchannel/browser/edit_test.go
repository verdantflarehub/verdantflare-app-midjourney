package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

// Capture the actual submit-jobs envelope without a browser or GPU time.
type capturePage struct {
	verb                     string
	editor, selected, parent any
	uploads                  int
	prompt                   string
	images, styles           int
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
		T                                            string
		EditorPageRequest, ImageWasEdited, ParentJob any
		Prompt                                       string
		Metadata                                     struct{ ImagePrompts, ImageReferences int }
	}
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return mjclient.FetchRes{}, err
	}
	p.verb, p.editor, p.selected, p.parent = body.T, body.EditorPageRequest, body.ImageWasEdited, body.ParentJob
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
			if tc.capability == "mj.v8_2.edit" {
				if page.verb != "edit_diffusion" || page.editor != true || page.selected != nil || page.parent != nil {
					t.Fatalf("wrong edit envelope %+v", page)
				}
			} else if page.verb != "imagine" || page.editor != nil {
				t.Fatalf("generation route changed %+v", page)
			}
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
		var rej *server.SubmitRejection
		if status != 422 || !errors.As(err, &rej) || rej.Reason != server.ReasonLocalValidationRejected {
			t.Fatalf("inputs=%v status=%d err=%v", inputs, status, err)
		}
	}
}

func TestSelectWithReference(t *testing.T) {
	encode := func(values ...byte) []byte {
		img := image.NewGray(image.Rect(0, 0, len(values), 1))
		copy(img.Pix, values)
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	for _, tc := range []struct {
		name  string
		mask  []byte
		valid bool
	}{
		{"valid", encode(255, 0), true}, {"empty", encode(0, 0), false}, {"full", encode(255, 255), false},
		{"size", encode(0), false}, {"partial", encode(1, 0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := &capturePage{}
			w := Worker{Client: mjclient.NewWithConn(page, mjclient.Config{})}
			r := server.Request{Model: "midjourney-v8.2", Capability: "mj.v8_2.inpaint",
				Parameters: map[string]any{"mode": "inpaint", "speed": "fast", "prompt": "match face"},
				Inputs:     []server.Input{{Role: "source", Bytes: encode(12, 90)}, {Role: "mask", Ordinal: 1, Bytes: tc.mask}, {Role: "image_prompt", Ordinal: 2, Bytes: encode(42, 43)}}}
			_, code, err := w.Submit(context.Background(), r)
			if !tc.valid {
				var rej *server.SubmitRejection
				if code != 422 || page.uploads != 0 || !errors.As(err, &rej) || rej.Reason != server.ReasonLocalValidationRejected {
					t.Fatalf("unexpected %d uploads %d", code, page.uploads)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if page.verb != "edit_diffusion" || page.editor != true || page.selected != true || page.parent != nil || code != 200 || page.images != 0 || page.uploads != 2 || page.prompt != "match face --ar 2:1 --edit https://example.org/1 https://example.org/2 --v 8.2" {
				t.Fatalf("%d %+v", code, page)
			}
			r.Inputs = r.Inputs[:2]
			if r.ValidateEditSource() == nil {
				t.Fatal("accepted missing identity")
			}
		})
	}
}

func TestEditAddKeepsOriginalSource(t *testing.T) {
	var source bytes.Buffer
	if err := png.Encode(&source, image.NewGray(image.Rect(0, 0, 1456, 816))); err != nil {
		t.Fatal(err)
	}
	page := &capturePage{}
	w := Worker{Client: mjclient.NewWithConn(page, mjclient.Config{})}
	r := server.Request{Capability: "mj.v8_2.edit", Model: "midjourney-v8.2",
		Parameters: map[string]any{"mode": "edit_add", "prompt": "match face", "speed": "fast"},
		Inputs:     []server.Input{{Role: "source", Bytes: source.Bytes()}, {Role: "image_prompt", Ordinal: 1}}}
	_, code, err := w.Submit(context.Background(), r)
	if page.verb != "edit_diffusion" || page.selected != nil || page.editor != true || err != nil || code != 200 || page.images != 0 || page.prompt != "match face --ar 16:9 --edit https://example.org/1 https://example.org/2 --v 8.2" {
		t.Fatalf("unexpected %d %+v %v", code, page, err)
	}
}
