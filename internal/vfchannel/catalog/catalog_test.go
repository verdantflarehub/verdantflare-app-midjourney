package catalog

import (
	"context"
	"encoding/json"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestImageWeightSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "channel.yaml")
	data := `schema_version: 1
channel_id: midjourney
capabilities:
  - capability_id: mj.v9.generate
    type: image
    model_id: midjourney-v9
    operation: image.generate
    execution_state: enabled
    parameter_schema: {type: object, properties: {prompt: {type: string}}}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	props := c.Capabilities[0].Parameters["properties"].(map[string]any)
	iw := props["iw"].(map[string]any)
	if props["prompt"] == nil || iw["minimum"] != 0 || iw["maximum"] != 3 || iw["default"] != 1 {
		t.Fatal(props)
	}
}

func TestCanonicalRFCVectors(t *testing.T) {
	got, err := Canonical([]byte(`{"z":1e-7,"a":1.0,"html":"<>&","zero":-0,"small":0.000001}`))
	if err != nil || string(got) != `{"a":1,"html":"<>&","small":0.000001,"z":1e-7,"zero":0}` {
		t.Fatal(string(got), err)
	}
	for _, bad := range []string{`{"a":1,"a":2}`, `{"x":"\ud800"}`, `{"x":1e999}`} {
		if _, err = Canonical([]byte(bad)); err == nil {
			t.Fatal("invalid JSON accepted", bad)
		}
	}
}
func TestValidationQuotaConcurrentAndRestart(t *testing.T) {
	now := time.Now().UTC()
	v := Validation{Capabilities: []string{"mj.v8_2.generate"}, ProjectIDs: []string{"project"}, MaxCalls: 3, ExpiresAt: now.Add(time.Hour), Speed: "relax"}
	raw, _ := json.Marshal(v)
	c := Catalog{Capabilities: []Capability{{ID: "mj.v8_2.generate", Model: "midjourney-v8.2", Operation: "image.generate", State: "adapter_connected_unverified"}}, Validation: ParseValidation(string(raw), now)}
	if c.Validation.Digest == "" {
		t.Fatal("validation closed")
	}
	path := filepath.Join(t.TempDir(), "channel.db")
	db, err := store.Open(context.Background(), path, "org")
	if err != nil {
		t.Fatal(err)
	}
	req := server.Request{Capability: "mj.v8_2.generate", Model: "midjourney-v8.2", Project: "project", Validation: true, Digest: c.Validation.Digest, Parameters: map[string]any{"speed": "relax"}}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if db.Write(context.Background(), func(tx *store.Tx) error { return c.Gate(tx, req) }) == nil {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 3 {
		t.Fatal(accepted.Load())
	}
	db.DB.Close()
	db, err = store.Open(context.Background(), path, "org")
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	if err = db.Write(context.Background(), func(tx *store.Tx) error { return c.Gate(tx, req) }); err == nil {
		t.Fatal("quota reset on restart")
	}
	req.Digest = "mismatch"
	if err = db.Write(context.Background(), func(tx *store.Tx) error { return c.Gate(tx, req) }); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	fastRaw, _ := json.Marshal(Validation{Capabilities: []string{"mj.v8_2.generate"}, ProjectIDs: []string{"project"}, MaxCalls: 2, ExpiresAt: now.Add(time.Hour), Speed: "fast"})
	if ParseValidation(string(fastRaw), now).Digest == "" {
		t.Fatal("explicit fast speed rejected")
	}
	turboRaw, _ := json.Marshal(Validation{Capabilities: []string{"mj.v8_2.generate"}, ProjectIDs: []string{"project"}, MaxCalls: 2, ExpiresAt: now.Add(time.Hour), Speed: "turbo"})
	if ParseValidation(string(turboRaw), now).Digest != "" {
		t.Fatal("turbo speed accepted")
	}
	v9Raw, _ := json.Marshal(Validation{Capabilities: []string{"mj.v9.generate"}, ProjectIDs: []string{"project"}, MaxCalls: 2, ExpiresAt: now.Add(time.Hour), Speed: "fast"})
	v9Cat := Catalog{Capabilities: []Capability{{ID: "mj.v9.generate", Model: "midjourney-v9", Operation: "image.generate", State: "adapter_connected_unverified"}}, Validation: ParseValidation(string(v9Raw), now)}
	v9Req := server.Request{Capability: "mj.v9.generate", Model: "midjourney-v9", Project: "project", Validation: true, Digest: v9Cat.Validation.Digest, Parameters: map[string]any{"speed": "fast", "thinking": true}}
	if err = db.Write(context.Background(), func(tx *store.Tx) error { return v9Cat.Gate(tx, v9Req) }); err != nil {
		t.Fatal("v9 gate rejected:", err)
	}

	editCat := Catalog{Capabilities: []Capability{
		{ID: "mj.v8_2.edit", Model: "midjourney-v8.2", Operation: "image.edit", State: "enabled"},
		{ID: "mj.niji_8.edit", Model: "midjourney-niji-8", Operation: "image.edit", State: "enabled"},
	}}
	if !executable(editCat.Capabilities[0]) || !executable(editCat.Capabilities[1]) {
		t.Fatal("edit capabilities must be executable")
	}
	editReq := server.Request{Capability: "mj.v8_2.edit", Model: "midjourney-v8.2", Inputs: []server.Input{{Role: "source", Ordinal: 0}}}
	if err = db.Write(context.Background(), func(tx *store.Tx) error { return editCat.Gate(tx, editReq) }); err != nil {
		t.Fatal("enabled edit with input rejected:", err)
	}
	if err = db.Write(context.Background(), func(tx *store.Tx) error {
		return editCat.Gate(tx, server.Request{Capability: "mj.v8_2.edit", Model: "midjourney-v8.2"})
	}); err == nil {
		t.Fatal("edit without inputs must be rejected")
	}
}

func TestQuoteModels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "channel.yaml")
	raw := `schema_version: 1
channel_id: midjourney
capabilities:
 - capability_id: mj.v9.generate
   type: image
   model_id: midjourney-v9
   operation: image.generate
   execution_state: enabled
   parameter_schema: {type: object, properties: {speed: {enum: [fast, relax]}}}
 - capability_id: mj.v8_2.inpaint
   type: image
   model_id: midjourney-v8.2
   operation: image.inpaint
   execution_state: adapter_connected_unverified
   parameter_schema: {type: object, properties: {speed: {enum: [fast]}}}
`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	items := c.QuoteModels("image.generate")
	if len(items) != 1 || len(items[0].Speeds) != 2 || len(c.QuoteModels("image.inpaint")) != 0 {
		t.Fatal(items)
	}
}
