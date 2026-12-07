package browser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFingerprintRecoveryAndDedup(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "accounts", "default", "fingerprint.json")
	b := filepath.Join(root, "accounts", "acct_12345678", "fingerprint.json")
	f := Fingerprint{OS: "linux", Width: 1600, Height: 900, Locale: "en-US", Timezone: "UTC", Vendor: "Intel", Renderer: "Mesa", Fonts: []string{"Arial"}}
	if _, err := PrepareFingerprint(a, f); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareFingerprint(b, f); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := os.WriteFile(a, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareFingerprint(a, f); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(a + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatal(matches)
	}
	f.Width++
	got, err := PrepareFingerprint(a, f)
	if err != nil || got.Width == f.Width {
		t.Fatal("identity changed", err)
	}
}
func TestChromeEscapesLabel(t *testing.T) {
	dir := t.TempDir()
	if err := RenderChrome(dir, "\"; }\nbody {", "#abcdef"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "chrome", "userChrome.css"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "body {") {
		t.Fatal("CSS injection")
	}
	if err = RenderChrome(dir, "label", "red; display:none"); err == nil {
		t.Fatal("color injection")
	}
}
