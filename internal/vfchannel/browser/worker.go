package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"strings"

	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

// MJ rounds generated pixel dimensions to blocks (e.g. 1456x816 is 16:9).
func sourceAspect(width, height int) string {
	for _, pair := range [][2]int{{1, 1}, {16, 9}, {9, 16}, {3, 2}, {2, 3}, {4, 3}, {3, 4}, {4, 5}, {5, 4}, {21, 9}, {9, 21}} {
		delta := width*pair[1] - height*pair[0]
		if delta < 0 {
			delta = -delta
		}
		if delta*200 <= height*pair[0] {
			return fmt.Sprintf("%d:%d", pair[0], pair[1])
		}
	}
	a, b := width, height
	for b != 0 {
		a, b = b, a%b
	}
	return fmt.Sprintf("%d:%d", width/a, height/a)
}

type Worker struct{ Client *mjclient.Client }

func (w Worker) Submit(ctx context.Context, r server.Request) (string, int, error) {
	switch r.Capability {
	case "mj.v8_2.inpaint", "mj.v9.generate", "mj.v8_2.generate", "mj.v8_2.edit", "mj.niji_8.generate", "mj.niji_8.edit":
	default:
		log.Printf("mj submit rejected locally: capability=%s model=%s err=capability not executable", r.Capability, r.Model)
		return "", 422, nil
	}
	var p struct {
		Prompt       string   `json:"prompt"`
		Speed        string   `json:"speed"`
		AR           string   `json:"ar"`
		HD           bool     `json:"hd"`
		Raw          bool     `json:"raw"`
		Thinking     bool     `json:"thinking"`
		Seed         *int64   `json:"seed"`
		IW           *float64 `json:"iw"`
		Stylize      *int     `json:"stylize"`
		Weird        *int     `json:"weird"`
		Chaos        *int     `json:"chaos"`
		Sref         string   `json:"sref"`
		StyleWeights []int    `json:"style_weights"`
		Sw           *int     `json:"sw"`
		No           string   `json:"no"`
		Personalize  string   `json:"personalize"`
		Mode         string   `json:"mode"`
		Stealth      bool     `json:"stealth"`
	}
	b, err := json.Marshal(r.Parameters)
	if err != nil {
		log.Printf("mj submit rejected locally: model=%s err=%v", r.Model, err)
		return "", 422, nil
	}
	if err = json.Unmarshal(b, &p); err != nil {
		log.Printf("mj submit rejected locally: model=%s err=%v", r.Model, err)
		return "", 422, nil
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
		IW:       p.IW,
		Stylize:  p.Stylize,
		Weird:    p.Weird,
		Chaos:    p.Chaos,
		Sref:     srefs,
		Sw:       p.Sw,
		No:       negs,
		Profile:  strings.TrimSpace(p.Personalize),
	}
	if _, err = params.Validate(); err != nil {
		log.Printf("mj submit rejected locally: model=%s err=%v", r.Model, err)
		return "", 422, nil
	}
	if err := r.ValidateImageWeight(p.IW, p.Mode); err != nil {
		return "", 422, nil
	}
	if err := r.ValidateEditSource(); err != nil {
		return "", 422, nil
	}
	selectEdit := r.Capability == "mj.v8_2.inpaint"
	if version == "8.2" && params.AR == "" && (selectEdit || r.Capability == "mj.v8_2.edit") {
		for _, in := range r.Inputs {
			if in.Role != "source" {
				continue
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(in.Bytes))
			if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 64*1024*1024 {
				return "", 422, nil
			}
			params.AR = sourceAspect(cfg.Width, cfg.Height)
		}
	}
	if selectEdit {
		// Work on a copy. Persisted inputs retain their original hashes for recovery.
		canvas, err := mjclient.SelectionPNG(r.Inputs[0].Bytes, r.Inputs[1].Bytes)
		if err != nil {
			return "", 422, nil
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, canvas); err != nil {
			return "", 422, nil
		}
		r.Inputs = []server.Input{{Role: "source", MIME: "image/png", Bytes: buf.Bytes()}, r.Inputs[2]}
	}
	editing := selectEdit || strings.HasSuffix(r.Capability, ".edit")
	promptText := p.Prompt
	if editing {
		promptText = strings.ReplaceAll(promptText, "@底图", "底图")
	}
	imageCount := 0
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
					log.Printf("mj submit rejected locally: model=%s err=invalid_style_references", r.Model)
					return "", 422, nil
				}
				params.Sref = append(params.Sref, fmt.Sprintf("%s::%d", u, p.StyleWeights[styleIndex]))
				styleIndex++
				continue
			}
			if editing && in.Role == "source" {
				// Only --edit binds the source. Repeating its URL changes the image prompt.
				params.EditURL = u
				promptText = strings.ReplaceAll(promptText, fmt.Sprintf("@图片%d", idx+1), "底图")
				continue
			}
			if selectEdit || (p.Mode == "edit_add" && in.Role == "image_prompt") {
				// Edit attachments belong together after --edit, never as image prompts.
				params.EditURL += " " + u
				continue
			}
			imageCount++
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
		log.Printf("mj submit rejected locally: model=%s err=invalid_style_references", r.Model)
		return "", 422, nil
	}
	if styleIndex > 0 {
		params.Sref = []string{strings.Join(params.Sref, " ")}
	}
	job, err := w.Client.Imagine(ctx, mjclient.ImagineReq{Selection: selectEdit, Prompt: promptText, ImagePrompts: prependURLs, ImageCount: imageCount, StyleCount: styleIndex, Params: params, Mode: mjapi.Mode(p.Speed), Private: p.Stealth})
	if err != nil {
		status, transportErr := classifySubmitError(r.Model, err)
		return "", status, transportErr
	}
	return string(job.ID), 200, nil
}

func classifySubmitError(model string, err error) (int, error) {
	var api *mjclient.APIError
	if errors.As(err, &api) {
		log.Printf("mj submit rejected: status=%d model=%s path=%s body=%s", api.Status, model, api.Path, api.Body)
		return api.Status, nil
	}
	var rej *mjapi.SubmitRejectedError
	if errors.As(err, &rej) {
		if rej.Kind == "softban" {
			log.Printf("mj submit rejected by provider moderation: model=%s reason=%s mj_softban=true job=%s (prompt rejected; account not blocked)", model, server.ReasonPromptModerationRejected, rej.JobID)
			return 422, &server.SubmitRejection{Reason: server.ReasonPromptModerationRejected}
		}
		log.Printf("mj submit rejected by provider: model=%s reason=%s kind=%s job=%s err=%v", model, server.ReasonProviderSubmitRejected, rej.Kind, rej.JobID, rej)
		return 422, &server.SubmitRejection{Reason: server.ReasonProviderSubmitRejected}
	}
	log.Printf("mj submit transport error: model=%s err=%v", model, err)
	return 0, err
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
	if j.Status == mjapi.StatusModerated {
		return "moderated", nil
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
