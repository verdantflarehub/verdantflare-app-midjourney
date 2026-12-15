package media

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"regexp"
)

type Output struct {
	Index    int    `json:"index"`
	Kind     string `json:"kind"`
	MIME     string `json:"mime"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	SHA256   string `json:"sha256"`
	Filename string `json:"filename"`
}
type Manifest struct {
	CallID  string   `json:"call_id"`
	JobID   string   `json:"provider_job_id"`
	Outputs []Output `json:"outputs"`
}

var callID = regexp.MustCompile(`^call_[0-9a-f]+$`)

func inspectWebP(b []byte) (int, int, bool) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	riffLen := int(uint32(b[4]) | uint32(b[5])<<8 | uint32(b[6])<<16 | uint32(b[7])<<24)
	if riffLen < 18 || riffLen+8 > len(b) {
		return 0, 0, false
	}
	var w, h int
	switch string(b[12:16]) {
	case "VP8 ":
		if b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0, false
		}
		w = int(uint16(b[26])|uint16(b[27])<<8) & 0x3fff
		h = int(uint16(b[28])|uint16(b[29])<<8) & 0x3fff
	case "VP8L":
		if b[20] != 0x2f {
			return 0, 0, false
		}
		bits := uint32(b[21]) | uint32(b[22])<<8 | uint32(b[23])<<16 | uint32(b[24])<<24
		w = int(bits&0x3fff) + 1
		h = int((bits>>14)&0x3fff) + 1
	case "VP8X":
		w = int(uint32(b[24])|uint32(b[25])<<8|uint32(b[26])<<16) + 1
		h = int(uint32(b[27])|uint32(b[28])<<8|uint32(b[29])<<16) + 1
	default:
		return 0, 0, false
	}
	if w <= 0 || h <= 0 || int64(w)*int64(h) > 64*1024*1024 {
		return 0, 0, false
	}
	return w, h, true
}

func Inspect(b []byte) (Output, error) {
	if len(b) == 0 || len(b) > 20<<20 {
		return Output{}, fmt.Errorf("invalid image size")
	}
	if w, h, ok := inspectWebP(b); ok {
		hash := sha256.Sum256(b)
		return Output{MIME: "image/webp", Width: w, Height: h, SHA256: hex.EncodeToString(hash[:])}, nil
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 64*1024*1024 {
		return Output{}, fmt.Errorf("invalid image")
	}
	if _, _, err = image.Decode(bytes.NewReader(b)); err != nil {
		return Output{}, fmt.Errorf("invalid image")
	}
	hash := sha256.Sum256(b)
	return Output{MIME: "image/" + format, Width: cfg.Width, Height: cfg.Height, SHA256: hex.EncodeToString(hash[:])}, nil
}
func Dir(root, id string) (string, error) {
	if !callID.MatchString(id) {
		return "", fmt.Errorf("invalid call id")
	}
	return filepath.Join(root, "calls", id, "outputs"), nil
}
func syncFile(path string, b []byte) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}

// Persist's hook allows crash injection at each durability boundary. The DB
// commit is deliberately a separate callback, after the directory fsync.
func Persist(root, id, job string, images [][]byte, hook func(string) error, commit func(Manifest) error) error {
	if len(images) != 1 && len(images) != 4 {
		return fmt.Errorf("invalid output count")
	}
	dir, err := Dir(root, id)
	if err != nil {
		return err
	}
	partial := filepath.Join(dir, ".partial")
	if err = os.MkdirAll(partial, 0700); err != nil {
		return err
	}
	m := Manifest{CallID: id, JobID: job}
	step := func(s string) error {
		if hook != nil {
			return hook(s)
		}
		return nil
	}
	for i, b := range images {
		o, e := Inspect(b)
		if e != nil {
			return e
		}
		o.Index = i + 1
		o.Kind = "cell"
		ext := "png"
		if o.MIME == "image/jpeg" {
			ext = "jpg"
		} else if o.MIME == "image/webp" {
			ext = "webp"
		}
		o.Filename = fmt.Sprintf("%d.%s", i+1, ext)
		if e = syncFile(filepath.Join(partial, o.Filename), b); e != nil {
			return e
		}
		m.Outputs = append(m.Outputs, o)
	}
	if err = step("partial"); err != nil {
		return err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err = syncFile(filepath.Join(partial, "manifest.json"), b); err != nil {
		return err
	}
	if err = step("partial_manifest"); err != nil {
		return err
	}
	for _, o := range m.Outputs {
		if err = os.Rename(filepath.Join(partial, o.Filename), filepath.Join(dir, o.Filename)); err != nil {
			return err
		}
		if err = step("rename_image"); err != nil {
			return err
		}
	}
	if err = os.Rename(filepath.Join(partial, "manifest.json"), filepath.Join(dir, "manifest.json")); err != nil {
		return err
	}
	if err = syncDir(dir); err != nil {
		return err
	}
	if err = step("manifest"); err != nil {
		return err
	}
	return commit(m)
}
func ReadManifest(root, id, job string) (Manifest, error) {
	dir, err := Dir(root, id)
	if err != nil {
		return Manifest{}, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err = json.Unmarshal(b, &m); err != nil {
		return m, err
	}
	if m.CallID != id || m.JobID != job || (len(m.Outputs) != 1 && len(m.Outputs) != 4) {
		return m, fmt.Errorf("manifest identity mismatch")
	}
	for i, o := range m.Outputs {
		if o.Index != i+1 {
			return m, fmt.Errorf("output order mismatch")
		}
		if _, err = Read(dir, o); err != nil {
			return m, err
		}
	}
	return m, nil
}
func Read(dir string, o Output) ([]byte, error) {
	if o.Index < 1 || o.Index > 4 || (o.Filename != fmt.Sprintf("%d.png", o.Index) && o.Filename != fmt.Sprintf("%d.jpg", o.Index) && o.Filename != fmt.Sprintf("%d.webp", o.Index)) {
		return nil, fmt.Errorf("invalid output path")
	}
	p := filepath.Join(dir, o.Filename)
	st, err := os.Lstat(p)
	if err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("output_missing")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("output_missing")
	}
	got, err := Inspect(b)
	if err != nil || got.SHA256 != o.SHA256 || got.Width != o.Width || got.Height != o.Height || got.MIME != o.MIME {
		return nil, fmt.Errorf("output_missing")
	}
	return b, nil
}

// Recover never submits. A complete manifest commits locally; all other
// partial/orphan files are discarded so the caller can read the original job.
func Recover(root, id, job string, commit func(Manifest) error) (bool, error) {
	m, err := ReadManifest(root, id, job)
	if err == nil {
		return true, commit(m)
	}
	dir, err := Dir(root, id)
	if err != nil {
		return false, err
	}
	if err = os.RemoveAll(dir); err != nil {
		return false, err
	}
	return false, nil
}
