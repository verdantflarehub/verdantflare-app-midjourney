package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

type Worker struct{ Client *mjclient.Client }

func (w Worker) Submit(ctx context.Context, r server.Request) (string, int, error) {
	switch r.Capability {
	case "mj.v9.generate", "mj.v8_2.generate", "mj.v8_2.edit", "mj.niji_8.generate", "mj.niji_8.edit":
	default:
		return "", 422, fmt.Errorf("capability not executable")
	}
	var p struct {
		Prompt       string `json:"prompt"`
		Speed        string `json:"speed"`
		AR           string `json:"ar"`
		HD           bool   `json:"hd"`
		Raw          bool   `json:"raw"`
		Thinking     bool   `json:"thinking"`
		Seed         *int64 `json:"seed"`
		Stylize      *int   `json:"stylize"`
		Weird        *int   `json:"weird"`
		Chaos        *int   `json:"chaos"`
		Sref         string `json:"sref"`
		StyleWeights []int  `json:"style_weights"`
		Sw           *int   `json:"sw"`
		No           string `json:"no"`
		Personalize  string `json:"personalize"`
		Mode         string `json:"mode"`
		Stealth      bool   `json:"stealth"`
	}
	b, err := json.Marshal(r.Parameters)
	if err != nil {
		return "", 422, err
	}
	if err = json.Unmarshal(b, &p); err != nil {
		return "", 422, err
	}
	version := "9"
	switch r.Model {
	case "midjourney-v8.2":
		version = "8.2"
	case "midjourney-niji-8":
		version = "niji 8"
	}
	var srefs, negs []string
	if strings.TrimSpace(p.Sref) != "" {
		srefs = strings.Fields(p.Sref)
	}
	if strings.TrimSpace(p.No) != "" {
		for _, part := range strings.Split(p.No, ",") {
			if tok := strings.TrimSpace(part); tok != "" {
				negs = append(negs, tok)
			}
		}
	}
	params := mjapi.Params{
		Version:  version,
		AR:       p.AR,
		HD:       p.HD,
		StyleRaw: p.Raw,
		Thinking: p.Thinking,
		Seed:     p.Seed,
		Stylize:  p.Stylize,
		Weird:    p.Weird,
		Chaos:    p.Chaos,
		Sref:     srefs,
		Sw:       p.Sw,
		No:       negs,
		Profile:  strings.TrimSpace(p.Personalize),
	}
	if _, err = params.Validate(); err != nil {
		return "", 422, err
	}
	promptText := p.Prompt
	var prependURLs []string
	styleIndex := 0
	if len(r.Inputs) > 0 {
		for idx, in := range r.Inputs {
			ext := "png"
			if in.MIME == "image/jpeg" {
				ext = "jpg"
			} else if in.MIME == "image/webp" {
				ext = "webp"
			}
			u, upErr := w.Client.UploadBytes(ctx, in.Bytes, fmt.Sprintf("ref_%d.%s", idx+1, ext))
			if upErr != nil {
				return "", 0, upErr
			}
			if in.Role == "style" {
				if styleIndex >= len(p.StyleWeights) {
					return "", 422, errors.New("invalid_style_references")
				}
				params.Sref = append(params.Sref, fmt.Sprintf("%s::%d", u, p.StyleWeights[styleIndex]))
				styleIndex++
				continue
			}
			replaced := false
			if idx == 0 && strings.Contains(promptText, "@底图") {
				promptText = strings.ReplaceAll(promptText, "@底图", u)
				replaced = true
			}
			tag := fmt.Sprintf("@图片%d", idx+1)
			if strings.Contains(promptText, tag) {
				promptText = strings.ReplaceAll(promptText, tag, u)
				replaced = true
			}
			if !replaced {
				prependURLs = append(prependURLs, u)
			}
		}
	}
	if styleIndex != len(p.StyleWeights) {
		return "", 422, errors.New("invalid_style_references")
	}
	if styleIndex > 0 {
		params.Sref = []string{strings.Join(params.Sref, " ")}
	}
	job, err := w.Client.Imagine(ctx, mjclient.ImagineReq{Prompt: promptText, ImagePrompts: prependURLs, ImageCount: len(r.Inputs) - styleIndex, StyleCount: styleIndex, Params: params, Mode: mjapi.Mode(p.Speed), Private: p.Stealth})
	if err != nil {
		var api *mjclient.APIError
		if errors.As(err, &api) {
			log.Printf("mj submit rejected: status=%d model=%s path=%s body=%s", api.Status, r.Model, api.Path, api.Body)
			return "", api.Status, nil
		}
		log.Printf("mj submit transport error: model=%s err=%v", r.Model, err)
		return "", 0, err
	}
	return string(job.ID), 200, nil
}
func (w Worker) job(ctx context.Context, id string) (mjapi.Job, error) {
	jobs, err := w.Client.Status(ctx, mjapi.JobID(id))
	if err != nil {
		return mjapi.Job{}, err
	}
	for _, j := range jobs {
		if string(j.ID) == id {
			return j, nil
		}
	}
	return mjapi.Job{}, fmt.Errorf("job not returned")
}
func (w Worker) Poll(ctx context.Context, id string) (string, error) {
	j, err := w.job(ctx, id)
	if err != nil {
		return "", err
	}
	if j.Status.OK() {
		return "succeeded", nil
	}
	if j.Status.Terminal() {
		return "failed", nil
	}
	return "running", nil
}
func (w Worker) Download(ctx context.Context, id string) ([][]byte, error) {
	j, err := w.job(ctx, id)
	if err != nil {
		return nil, err
	}
	if !j.Status.OK() {
		return nil, fmt.Errorf("job not complete")
	}
	return w.Client.DownloadCells(ctx, j)
}
func (w Worker) VerifyJob(ctx context.Context, id string) error {
	// Status permits arbitrary job IDs; only the authenticated own history is proof.
	cursor := ""
	for page := 0; page < 100; page++ {
		jobs, next, err := w.Client.History(ctx, 100, cursor)
		if err != nil {
			return err
		}
		for _, job := range jobs {
			if string(job.ID) == id {
				return nil
			}
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return fmt.Errorf("job absent from account history")
}
