package mjapi

import (
	"strings"
	"testing"
)

func TestChannelVersions(t *testing.T) {
	for _, v := range []string{"8.2", "niji 8", "niji8"} {
		if _, e := (Params{Version: v}).Validate(); e != nil {
			t.Fatal(e)
		}
	}
	for _, v := range []string{"8.3", "niji 9"} {
		if _, e := (Params{Version: v}).Validate(); e == nil {
			t.Fatalf("accepted %s", v)
		}
	}
}
func TestChannelFlags(t *testing.T) {
	p := Params{Version: "8.2", StyleRaw: true, HD: true}
	if p.String() != "--v 8.2 --raw --hd" {
		t.Fatal(p.String())
	}
	p.Version = "7"
	if !strings.Contains(p.String(), "--style raw") {
		t.Fatal(p.String())
	}
	p = Params{Version: "niji 8"}
	if p.String() != "--niji 8" {
		t.Fatal(p.String())
	}
	p.Cref = []string{"reference"}
	if _, e := p.Validate(); e == nil {
		t.Fatal("cref allowed")
	}
	p.Cref = nil
	n := 0
	p.Cw = &n
	if _, e := p.Validate(); e == nil {
		t.Fatal("cw allowed")
	}
}
