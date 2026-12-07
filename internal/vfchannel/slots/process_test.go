package slots

import (
	"context"
	"errors"
	"testing"
)

type processFake struct {
	identity       ProcessIdentity
	alive, locked  bool
	kills, deletes int
}

func (f *processFake) Inspect(int) (ProcessIdentity, bool, error) { return f.identity, f.alive, nil }
func (f *processFake) SignalGroup(_ int, _ bool) error            { f.kills++; f.alive = false; return nil }
func (f *processFake) Wait(context.Context, int) error            { return nil }
func (f *processFake) LockProfile(string) (func(), error) {
	if f.locked {
		return nil, errors.New("locked")
	}
	return func() {}, nil
}
func (f *processFake) RemoveParentLock(string) error { f.deletes++; return nil }
func (f *processFake) RemoveRecord() error           { return nil }
func TestProcessOwnershipAndProfileLock(t *testing.T) {
	r := ProcessRecord{12, 12, "tick", "/run/slots/a/launcher.py"}
	good := ProcessIdentity{1000, 12, "tick", r.Launcher}
	for _, bad := range []ProcessIdentity{{1001, 12, "tick", r.Launcher}, {1000, 12, "reused", r.Launcher}, {1000, 12, "tick", "/run/slots/b/launcher.py"}} {
		f := &processFake{identity: bad, alive: true}
		if e := Reap(context.Background(), r, "profile", f); e != nil {
			t.Fatal(e)
		}
		if f.kills != 0 {
			t.Fatal("foreign PID killed")
		}
	}
	f := &processFake{identity: good, alive: true}
	if e := Reap(context.Background(), r, "profile", f); e != nil || f.kills != 1 {
		t.Fatal(e, f.kills)
	}
	f = &processFake{locked: true}
	if e := Reap(context.Background(), r, "profile", f); e == nil || f.deletes != 0 {
		t.Fatal("held profile lock ignored")
	}
}
