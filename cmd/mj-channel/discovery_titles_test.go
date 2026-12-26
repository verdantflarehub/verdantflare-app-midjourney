package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ehmo/mj/internal/vfchannel/catalog"
)

func TestDiscoveryModelTitles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "channel.yaml")
	data := `schema_version: 1
channel_id: midjourney
capabilities:
  - {capability_id: mj.v9.generate, type: image, model_id: midjourney-v9, operation: image.generate, execution_state: enabled, parameter_schema: {type: object}}
  - {capability_id: mj.v8_2.edit, type: image, model_id: midjourney-v8.2, operation: image.edit, execution_state: enabled, parameter_schema: {type: object}}
  - {capability_id: mj.niji_8.generate, type: image, model_id: midjourney-niji-8, operation: image.generate, execution_state: enabled, parameter_schema: {type: object}}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Load(path, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(discoveryCapabilities(c.Document()))
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"midjourney-v9": "Midjourney v9", "midjourney-v8.2": "Midjourney v8.2", "midjourney-niji-8": "Midjourney Niji 8"}
	for _, row := range rows {
		id, _ := row["model_id"].(string)
		title, ok := want[id]
		if !ok || row["display_name"] != title || row["card_title"] != title {
			t.Fatalf("unexpected registration: %v", row)
		}
		delete(want, id)
	}
	if len(want) != 0 {
		t.Fatalf("missing models: %v", want)
	}
}
