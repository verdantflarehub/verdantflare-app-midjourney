package browser

import (
	"context"
	"encoding/json"
	"fmt"
	gomoufox "github.com/ehmo/gomoufox"
	"github.com/ehmo/gomoufox/camoufoxcfg"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/slots"
	"os"
	"path/filepath"
	"time"
)

type Fingerprint struct {
	OS       string   `json:"os"`
	Width    int      `json:"width"`
	Height   int      `json:"height"`
	Locale   string   `json:"locale"`
	Timezone string   `json:"timezone"`
	Vendor   string   `json:"webgl_vendor"`
	Renderer string   `json:"webgl_renderer"`
	Fonts    []string `json:"fonts"`
}

func LoadFingerprint(path string, initial Fingerprint) (Fingerprint, error) {
	b, e := os.ReadFile(path)
	if e == nil {
		var f Fingerprint
		e = json.Unmarshal(b, &f)
		if e != nil {
			return f, e
		}
		if f.OS == "" || f.Width < 1 || f.Height < 1 || f.Timezone == "" || f.Vendor == "" || len(f.Fonts) == 0 {
			return f, fmt.Errorf("invalid persisted fingerprint")
		}
		return f, nil
	}
	if !os.IsNotExist(e) {
		return Fingerprint{}, e
	}
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return Fingerprint{}, e
	}
	b, e = json.Marshal(initial)
	if e != nil {
		return Fingerprint{}, e
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		return LoadFingerprint(path, initial)
	}
	if e != nil {
		return Fingerprint{}, e
	}
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return Fingerprint{}, e
	}
	if ce != nil {
		return Fingerprint{}, ce
	}
	return initial, nil
}
func PrepareVenv(dir, shared string) error {
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	for _, name := range []string{"bin", "lib", "lib64", "include", "pyvenv.cfg"} {
		target := filepath.Join(shared, name)
		if _, e := os.Stat(target); os.IsNotExist(e) {
			continue
		} else if e != nil {
			return e
		}
		p := filepath.Join(dir, name)
		if current, e := os.Readlink(p); e == nil {
			if current != target {
				return fmt.Errorf("venv target mismatch")
			}
			continue
		}
		if e := os.Symlink(target, p); e != nil {
			return e
		}
	}
	return nil
}
func Options(s slots.Spec, f Fingerprint) []gomoufox.Option {
	return []gomoufox.Option{
		gomoufox.WithAutoInstall(false), gomoufox.WithVenvDir(s.Venv), gomoufox.WithBrowserArgs("--class", s.Class, "--name", s.Class),
		gomoufox.WithOS(camoufoxcfg.OS(f.OS)), gomoufox.WithScreen(f.Width, f.Height), gomoufox.WithWindow(f.Width, f.Height), gomoufox.WithLocale(f.Locale), gomoufox.WithWebGL(f.Vendor, f.Renderer), gomoufox.WithFonts(f.Fonts...), gomoufox.WithFingerprintOverride(camoufoxcfg.FingerprintOverride{"timezone": f.Timezone}),
	}
}
func Launch(ctx context.Context, s slots.Spec, f Fingerprint, shared string) (*mjclient.Client, error) {
	if s.Proxy == "" {
		return nil, fmt.Errorf("proxy required")
	}
	if e := recoverProcess(ctx, s); e != nil {
		return nil, e
	}
	if e := PrepareVenv(s.Venv, shared); e != nil {
		return nil, e
	}
	saved, e := PrepareFingerprint(s.Fingerprint, f)
	if e != nil {
		return nil, e
	}
	if e = RenderChrome(s.Profile, s.ID, "#62a8e5"); e != nil {
		return nil, e
	}
	c, err := mjclient.New(ctx, mjclient.Config{ProfileDir: s.Profile, Headless: false, Proxy: s.Proxy, MinSubmitGap: 12 * time.Second, NoSubmitRetry: true, LaunchOptions: Options(s, saved)})
	if err != nil {
		return nil, err
	}
	if err = recordProcess(s); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}
