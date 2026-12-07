package media

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func sample() []byte {
	i := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	i.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var b bytes.Buffer
	png.Encode(&b, i)
	return b.Bytes()
}
func TestCrashBoundaries(t *testing.T) {
	for _, point := range []string{"partial", "partial_manifest", "rename_image", "manifest"} {
		t.Run(point, func(t *testing.T) {
			root := t.TempDir()
			commits := 0
			commit := func(Manifest) error { commits++; return nil }
			e := Persist(root, "call_abcd", "job", [][]byte{sample(), sample(), sample(), sample()}, func(p string) error {
				if p == point {
					return errors.New("crash")
				}
				return nil
			}, commit)
			if e == nil || commits != 0 {
				t.Fatal("fault not injected")
			}
			complete, e := Recover(root, "call_abcd", "job", commit)
			if e != nil {
				t.Fatal(e)
			}
			if complete != (point == "manifest") {
				t.Fatal("bad recovery")
			}
			if point == "manifest" && commits != 1 {
				t.Fatal("manifest not committed")
			}
			if !complete {
				dir, _ := Dir(root, "call_abcd")
				if _, e = os.Stat(dir); !os.IsNotExist(e) {
					t.Fatal("orphans retained")
				}
			}
		})
	}
}
func TestTamperAndPath(t *testing.T) {
	root := t.TempDir()
	var m Manifest
	if e := Persist(root, "call_abcd", "job", [][]byte{sample()}, nil, func(v Manifest) error { m = v; return nil }); e != nil {
		t.Fatal(e)
	}
	dir, _ := Dir(root, "call_abcd")
	if _, e := Read(dir, m.Outputs[0]); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, m.Outputs[0].Filename), []byte("bad"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := Read(dir, m.Outputs[0]); e == nil {
		t.Fatal("corruption ignored")
	}
	m.Outputs[0].Filename = "../outside.png"
	if _, e := Read(dir, m.Outputs[0]); e == nil {
		t.Fatal("path escape")
	}
	if _, e := Dir(root, "../account"); e == nil {
		t.Fatal("id escape")
	}
}
