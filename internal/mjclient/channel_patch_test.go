package mjclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	gomoufox "github.com/ehmo/gomoufox"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
)

func pngBytes(i image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, i); err != nil {
		panic(err)
	}
	return b.Bytes()
}
func TestMaskPixels(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 80, A: 255})
		}
	}
	for _, n := range []int{0, 1, 6} {
		mask := image.NewGray(src.Bounds())
		for i := 0; i < n; i++ {
			mask.SetGray(i%3, i/3, color.Gray{Y: 1})
		}
		got, e := MaskCanvas(pngBytes(src), pngBytes(mask))
		if e != nil {
			t.Fatal(e)
		}
		transparent := 0
		for y := 0; y < 2; y++ {
			for x := 0; x < 3; x++ {
				if got.NRGBAAt(x, y).A == 0 {
					transparent++
				} else if got.NRGBAAt(x, y) != src.NRGBAAt(x, y) {
					t.Fatal("unchanged pixel damaged")
				}
			}
		}
		if transparent != n {
			t.Fatalf("got %d want %d", transparent, n)
		}
	}
	if _, e := MaskCanvas(pngBytes(src), pngBytes(image.NewGray(image.Rect(0, 0, 2, 3)))); e == nil {
		t.Fatal("mismatch accepted")
	}
}

type fakeParked struct {
	origin  string
	dead    bool
	fetches int
}

func (p *fakeParked) EvaluateIntoJSON(_ context.Context, _ string, dst any, _ ...any) error {
	if p.dead {
		return errors.New("closed")
	}
	b, _ := json.Marshal(p.origin)
	return json.Unmarshal(b, dst)
}
func (p *fakeParked) Goto(_ context.Context, _ string, _ ...gomoufox.GotoOption) (*gomoufox.Response, error) {
	p.origin = apiBase
	return nil, nil
}
func (p *fakeParked) FetchBytesWithOptions(_ context.Context, _ string, _ string, _ map[string]string, _ []byte, _ gomoufox.FetchBytesOptions) (gomoufox.FetchBytesResult, error) {
	p.fetches++
	return gomoufox.FetchBytesResult{StatusCode: 200}, nil
}
func TestConcurrentPageRepair(t *testing.T) {
	for _, dead := range []bool{true, false} {
		t.Run(map[bool]string{true: "closed", false: "cross-origin"}[dead], func(t *testing.T) {
			old := &fakeParked{origin: "https://elsewhere.invalid", dead: dead}
			fresh := &fakeParked{}
			created := 0
			l := &localPageConn{page: old, newPage: func(context.Context) (parkedPage, error) { created++; return fresh, nil }}
			var wg sync.WaitGroup
			for i := 0; i < 20; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if _, e := l.Fetch(context.Background(), FetchReq{}); e != nil {
						t.Error(e)
					}
				}()
			}
			wg.Wait()
			if created != 1 || l.rebuilds.Load() != 1 || fresh.fetches != 20 {
				t.Fatalf("created=%d fetches=%d", created, fresh.fetches)
			}
		})
	}
}
