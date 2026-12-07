package browser

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

var fingerprintMu sync.Mutex

func validFingerprint(f Fingerprint) bool {
	if f.OS == "linux" && f.Vendor == "Intel" && f.Renderer == "Mesa Intel(R) UHD Graphics" {
		return false
	}
	return f.OS != "" && f.Width > 0 && f.Height > 0 && f.Locale != "" && f.Timezone != "" && f.Vendor != "" && f.Renderer != "" && len(f.Fonts) > 0
}
func atomicProfileFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".profile-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, path)
}

// PrepareFingerprint checks all accounts, including disabled and archived ones.
// A valid persisted identity is never silently changed. Corruption is retained
// under a unique quarantine name before the replacement is atomically installed.
func PrepareFingerprint(path string, initial Fingerprint) (Fingerprint, error) {
	fingerprintMu.Lock()
	defer fingerprintMu.Unlock()
	if !validFingerprint(initial) {
		return Fingerprint{}, fmt.Errorf("invalid initial fingerprint")
	}
	selected := initial
	b, err := os.ReadFile(path)
	corrupt := false
	if err == nil {
		corrupt = json.Unmarshal(b, &selected) != nil || !validFingerprint(selected)
		if corrupt {
			selected = initial
		}
	} else if !os.IsNotExist(err) {
		return Fingerprint{}, err
	}
	hashOf := func(f Fingerprint) [32]byte { b, _ := json.Marshal(f); return sha256.Sum256(b) }
	wanted := hashOf(selected)
	siblings, err := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(path)), "*", "fingerprint.json"))
	if err != nil {
		return Fingerprint{}, err
	}
	for _, other := range siblings {
		if filepath.Clean(other) == filepath.Clean(path) {
			continue
		}
		b, e := os.ReadFile(other)
		if e != nil {
			return Fingerprint{}, e
		}
		var f Fingerprint
		if json.Unmarshal(b, &f) == nil && validFingerprint(f) && hashOf(f) == wanted {
			return Fingerprint{}, fmt.Errorf("duplicate account fingerprint")
		}
	}
	if b != nil && !corrupt {
		return selected, nil
	}
	if corrupt {
		if err = os.Rename(path, path+".corrupt-"+fmt.Sprint(time.Now().UnixNano())); err != nil {
			return Fingerprint{}, err
		}
	}
	b, err = json.Marshal(selected)
	if err != nil {
		return Fingerprint{}, err
	}
	if err = atomicProfileFile(path, b); err != nil {
		return Fingerprint{}, err
	}
	return selected, nil
}

var cssColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func RenderChrome(profile, label, color string) error {
	if !cssColor.MatchString(color) {
		return fmt.Errorf("invalid account color")
	}
	// CSS hex escapes prevent quotes, backslashes and line breaks from becoming syntax.
	escaped := ""
	for _, r := range label {
		escaped += fmt.Sprintf("\\%x ", r)
	}
	css := fmt.Sprintf("#nav-bar::before { content: \"%s\"; color: %s; padding: 0.5em; font-weight: bold; }\n", escaped, color)
	if err := atomicProfileFile(filepath.Join(profile, "chrome", "userChrome.css"), []byte(css)); err != nil {
		return err
	}
	// This is a dedicated channel profile; preserve unrelated user preferences.
	path := filepath.Join(profile, "user.js")
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	const pref = "user_pref(\"toolkit.legacyUserProfileCustomizations.stylesheets\", true);\n"
	if bytes.Contains(b, []byte(pref)) {
		return nil
	}
	return atomicProfileFile(path, append(b, []byte(pref)...))
}
