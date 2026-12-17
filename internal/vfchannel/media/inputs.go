package media

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

var inputName = regexp.MustCompile(`^(image_prompt|source|mask|style)_[0-9]+\.(png|jpg|webp)$`)

func PersistInput(root, id, role string, ordinal int, b []byte) (string, string, error) {
	if !callID.MatchString(id) || ordinal < 0 || (role != "image_prompt" && role != "source" && role != "mask" && role != "style") {
		return "", "", fmt.Errorf("invalid input identity")
	}
	o, err := Inspect(b)
	if err != nil {
		return "", "", err
	}
	ext := "png"
	if o.MIME == "image/jpeg" {
		ext = "jpg"
	} else if o.MIME == "image/webp" {
		ext = "webp"
	}
	name := fmt.Sprintf("%s_%d.%s", role, ordinal, ext)
	dir := filepath.Join(root, "calls", id, "inputs")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	path := filepath.Join(dir, name)
	if err = syncFile(path+".partial", b); err != nil {
		return "", "", err
	}
	if err = os.Rename(path+".partial", path); err != nil {
		return "", "", err
	}
	if err = syncDir(dir); err != nil {
		return "", "", err
	}
	return name, o.SHA256, nil
}
func ReadInput(root, id, name, digest string) ([]byte, string, error) {
	if !callID.MatchString(id) || !inputName.MatchString(name) {
		return nil, "", fmt.Errorf("invalid input path")
	}
	path := filepath.Join(root, "calls", id, "inputs", name)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return nil, "", fmt.Errorf("input missing")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	o, err := Inspect(b)
	if err != nil || o.SHA256 != digest {
		return nil, "", fmt.Errorf("input corrupt")
	}
	return b, o.MIME, nil
}
