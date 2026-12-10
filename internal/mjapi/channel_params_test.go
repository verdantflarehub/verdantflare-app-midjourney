package mjapi

import (
	"strings"
	"testing"
)

func TestChannelVersions(t *testing.T) {
	for _, v := range []string{"8.2", "9", "niji 8", "niji8"} {
		if _, e := (Params{Version: v}).Validate(); e != nil {
			t.Fatal(e)
		}
	}
	for _, v := range []string{"8.3", "9.1", "niji 9"} {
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
	v9 := Params{Version: "9", StyleRaw: true, HD: true, Thinking: true}
	if _, e := v9.Validate(); e != nil {
		t.Fatal(e)
	}
	if v9.String() != "--v 9 --raw --hd --thinking" {
		t.Fatal(v9.String())
	}
	for _, nonV9 := range []string{"7", "8.2", "niji 8"} {
		if _, e := (Params{Version: nonV9, Thinking: true}).Validate(); e == nil {
			t.Fatalf("thinking allowed on %s", nonV9)
		}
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
