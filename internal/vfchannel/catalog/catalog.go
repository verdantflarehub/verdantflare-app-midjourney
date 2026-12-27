package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/cyberphone/json-canonicalization/go/src/webpki.org/jsoncanonicalizer"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"gopkg.in/yaml.v3"
)

type Capability struct {
	ID          string         `json:"capability_id" yaml:"capability_id"`
	Type        string         `json:"type" yaml:"type"`
	Model       string         `json:"model_id" yaml:"model_id"`
	DisplayName string         `json:"display_name,omitempty" yaml:"-"`
	CardTitle   string         `json:"card_title,omitempty" yaml:"-"`
	Operation   string         `json:"operation" yaml:"operation"`
	Parameters  map[string]any `json:"parameter_schema" yaml:"parameter_schema"`
	State       string         `json:"execution_state" yaml:"execution_state"`
}
type Catalog struct {
	Schema       int            `json:"schema_version" yaml:"schema_version"`
	Channel      string         `json:"channel_id" yaml:"channel_id"`
	Name         string         `json:"channel_name" yaml:"channel_name"`
	Version      string         `json:"version" yaml:"version"`
	Capabilities []Capability   `json:"capabilities" yaml:"capabilities"`
	Activity     map[string]any `json:"-" yaml:"activity"`
	Validation   Validation     `json:"-" yaml:"-"`
}
type Validation struct {
	Capabilities []string  `json:"capabilities"`
	ProjectIDs   []string  `json:"projectIds"`
	MaxCalls     int       `json:"maxCalls"`
	ExpiresAt    time.Time `json:"expiresAt"`
	Speed        string    `json:"speed"`
	Digest       string    `json:"-"`
}

func Canonical(raw []byte) ([]byte, error) { return jsoncanonicalizer.Transform(raw) }
func ParseValidation(raw string, now time.Time) Validation {
	var v Validation
	canonical, err := Canonical([]byte(raw))
	if err != nil {
		return v
	}
	d := json.NewDecoder(bytes.NewReader(canonical))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || v.MaxCalls < 1 || len(v.Capabilities) == 0 || len(v.ProjectIDs) == 0 || (v.Speed != "relax" && v.Speed != "fast") || !v.ExpiresAt.After(now) || v.ExpiresAt.After(now.Add(7*24*time.Hour)) {
		return Validation{}
	}
	hash := sha256.Sum256(canonical)
	v.Digest = hex.EncodeToString(hash[:])
	return v
}
func Load(path, validation string) (*Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Catalog
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err = d.Decode(&c); err != nil {
		return nil, err
	}
	if c.Schema != 1 || c.Channel != "midjourney" {
		return nil, fmt.Errorf("invalid channel catalog")
	}
	seen := map[string]bool{}
	titles := map[string]string{
		"midjourney-v9":     "Midjourney v9",
		"midjourney-v8.2":   "Midjourney v8.2",
		"midjourney-niji-8": "Midjourney Niji 8",
	}
	for i, cap := range c.Capabilities {
		c.Capabilities[i].DisplayName = titles[cap.Model]
		c.Capabilities[i].CardTitle = titles[cap.Model]
		if seen[cap.ID] || cap.Type != "image" || cap.Parameters["type"] != "object" {
			return nil, fmt.Errorf("invalid capability")
		}
		seen[cap.ID] = true
		if cap.ID == "mj.v9.generate" && executable(cap) {
			props, _ := cap.Parameters["properties"].(map[string]any)
			if props == nil {
				props = map[string]any{}
				cap.Parameters["properties"] = props
			}
			props["iw"] = map[string]any{"type": "number", "minimum": 0, "maximum": 3, "default": 1, "description": "Requires an image_prompt input"}
		}
		if cap.State != "enabled" && cap.State != "adapter_connected_unverified" && cap.State != "catalog_only" {
			return nil, fmt.Errorf("invalid execution state")
		}
		if cap.State != "catalog_only" && !executable(cap) {
			return nil, fmt.Errorf("capability has no validated adapter")
		}
	}
	c.Validation = ParseValidation(validation, time.Now())
	return &c, nil
}
func executable(c Capability) bool {
	if c.Operation == "image.generate" {
		return (c.ID == "mj.v9.generate" && c.Model == "midjourney-v9") ||
			(c.ID == "mj.v8_2.generate" && c.Model == "midjourney-v8.2") ||
			(c.ID == "mj.niji_8.generate" && c.Model == "midjourney-niji-8")
	}
	if c.Operation == "image.inpaint" {
		return c.ID == "mj.v8_2.inpaint" && c.Model == "midjourney-v8.2"
	}
	if c.Operation == "image.edit" {
		return (c.ID == "mj.v8_2.edit" && c.Model == "midjourney-v8.2") ||
			(c.ID == "mj.niji_8.edit" && c.Model == "midjourney-niji-8")
	}
	return false
}
func (c *Catalog) QuoteModels(operation string) []server.QuoteModel {
	rows := []server.QuoteModel{}
	for _, cap := range c.Capabilities {
		if cap.State != "enabled" || cap.Operation != operation || !executable(cap) {
			continue
		}
		props, _ := cap.Parameters["properties"].(map[string]any)
		speed, _ := props["speed"].(map[string]any)
		options, _ := speed["enum"].([]any)
		var speeds []string
		for _, v := range options {
			if name, ok := v.(string); ok && (name == "relax" || name == "fast" || name == "turbo") && !slices.Contains(speeds, name) {
				speeds = append(speeds, name)
			}
		}
		if len(speeds) > 0 {
			rows = append(rows, server.QuoteModel{Model: cap.Model, Capability: cap.ID, Speeds: speeds})
		}
	}
	return rows
}

func (c *Catalog) SupportsQuote(model, capability string) bool {
	for _, entry := range c.Capabilities {
		if entry.ID == capability && entry.Model == model && executable(entry) {
			return true
		}
	}
	return false
}

func (c *Catalog) Gate(t *store.Tx, r server.Request) error {
	denied := func() error { return &server.Error{Code: "capability_not_supported", Status: 422} }
	for _, cap := range c.Capabilities {
		if cap.ID != r.Capability || cap.Model != r.Model {
			continue
		}
		normal := 0
		for _, input := range r.Inputs {
			if input.Role != "style" {
				normal++
			}
		}
		if !executable(cap) || normal > 4 || len(r.Inputs)-normal > 4 || (cap.Operation == "image.edit" && normal < 1) {
			return denied()
		}
		if cap.State == "enabled" {
			return nil
		}
		v := c.Validation
		if cap.State != "adapter_connected_unverified" || !r.Validation || v.Digest == "" || r.Digest != v.Digest || !time.Now().Before(v.ExpiresAt) || r.Parameters["speed"] != v.Speed || !slices.Contains(v.Capabilities, r.Capability) || !slices.Contains(v.ProjectIDs, r.Project) {
			return denied()
		}
		return store.Quota(t, v.Digest, r.Capability, v.MaxCalls)
	}
	return denied()
}
func (c *Catalog) Document() any {
	return map[string]any{"schema_version": 1, "channel_id": c.Channel, "version": c.Version, "capabilities": c.Capabilities, "first_validation_digest": c.Validation.Digest, "first_validation_expires_at": c.Validation.ExpiresAt}
}
