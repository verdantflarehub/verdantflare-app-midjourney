package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"github.com/ehmo/mj/internal/mjapi"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/server"
)

type Worker struct{ Client *mjclient.Client }

func (w Worker) Submit(ctx context.Context, r server.Request) (string, int, error) {
	// Uncaptured edit/upscale wire formats remain closed, never fall back to v7.
	if r.Capability != "mj.v9.generate" && r.Capability != "mj.v8_2.generate" && r.Capability != "mj.niji_8.generate" {
		return "", 422, fmt.Errorf("capability not executable")
	}
	var p struct {
		Prompt   string `json:"prompt"`
		Speed    string `json:"speed"`
		AR       string `json:"ar"`
		HD       bool   `json:"hd"`
		Raw      bool   `json:"raw"`
		Thinking bool   `json:"thinking"`
		Seed     *int64 `json:"seed"`
		Stylize  *int   `json:"stylize"`
		Chaos    *int   `json:"chaos"`
		Stealth  bool   `json:"stealth"`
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
	params := mjapi.Params{Version: version, AR: p.AR, HD: p.HD, StyleRaw: p.Raw, Thinking: p.Thinking, Seed: p.Seed, Stylize: p.Stylize, Chaos: p.Chaos}
	if _, err = params.Validate(); err != nil {
		return "", 422, err
	}
	if len(r.Inputs) > 0 {
		return "", 422, fmt.Errorf("image prompt wire format not validated")
	}
	job, err := w.Client.Imagine(ctx, mjclient.ImagineReq{Prompt: p.Prompt, Params: params, Mode: mjapi.Mode(p.Speed), Private: p.Stealth})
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
