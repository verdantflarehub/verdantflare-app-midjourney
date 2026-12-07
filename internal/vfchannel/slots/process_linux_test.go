//go:build linux

package slots

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func TestLinuxProcIdentityAndFlock(t *testing.T) {
	ops := OSProcessOps{Record: filepath.Join(t.TempDir(), "slot.json")}
	identity, alive, err := ops.Inspect(os.Getpid())
	if err != nil || !alive || identity.UID != os.Getuid() || identity.Start == "" || identity.PGID != syscall.Getpgrp() {
		t.Fatal(identity, alive, err)
	}
	if _, err = strconv.ParseUint(identity.Start, 10, 64); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	unlock, err := ops.LockProfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := ops.LockProfile(dir); err == nil {
		second()
		t.Fatal("double flock acquired")
	}
	unlock()
	unlock, err = ops.LockProfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if err = ops.SignalGroup(syscall.Getpgrp(), false); err == nil {
		t.Fatal("own group allowed")
	}
}
