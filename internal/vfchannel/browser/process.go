package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ehmo/mj/internal/vfchannel/slots"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func processPaths(s slots.Spec) (string, string, string) {
	return filepath.Join(filepath.Dir(s.Venv), "slot.json"), filepath.Join(s.Venv, "gomoufox_sidecar.pid"), filepath.Join(s.Venv, "gomoufox_sidecar_launcher.py")
}
func recoverProcess(ctx context.Context, s slots.Spec) error {
	record, pidfile, launcher := processPaths(s)
	ops := slots.OSProcessOps{Record: record}
	if err := os.MkdirAll(s.Profile, 0700); err != nil {
		return err
	}
	b, err := os.ReadFile(record)
	if err == nil {
		var r slots.ProcessRecord
		if json.Unmarshal(b, &r) != nil || r.Launcher != launcher {
			return fmt.Errorf("invalid slot process record")
		}
		if err = slots.Reap(ctx, r, s.Profile, ops); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	} else {
		unlock, e := ops.LockProfile(s.Profile)
		if e != nil {
			return e
		}
		defer unlock()
		// An unrecorded live sidecar cannot be safely killed or replaced.
		if raw, e := os.ReadFile(pidfile); e == nil {
			pid, e := strconv.Atoi(strings.TrimSpace(string(raw)))
			if e == nil {
				_, alive, e := ops.Inspect(pid)
				if e != nil {
					return e
				}
				if alive {
					return fmt.Errorf("unrecorded live sidecar")
				}
			}
		}
		if err = ops.RemoveParentLock(s.Profile); err != nil {
			return err
		}
	}
	// Prevent upstream's PID-only reaper from signaling a reused foreign PID.
	if err = os.Remove(pidfile); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
func recordProcess(s slots.Spec) error {
	record, pidfile, launcher := processPaths(s)
	raw, err := os.ReadFile(pidfile)
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return err
	}
	identity, alive, err := (slots.OSProcessOps{Record: record}).Inspect(pid)
	if err != nil {
		return err
	}
	if !alive || identity.UID != 1000 || identity.PGID != pid || !strings.Contains(identity.Command, launcher) {
		return fmt.Errorf("unexpected sidecar process identity")
	}
	b, err := json.Marshal(slots.ProcessRecord{PID: pid, PGID: identity.PGID, Start: identity.Start, Launcher: launcher})
	if err != nil {
		return err
	}
	return atomicProfileFile(record, b)
}

// ReapRecordedSlot is the bounded shutdown fallback; it applies the same
// identity checks as startup and never signals an unrecorded process.
func ReapRecordedSlot(ctx context.Context, s slots.Spec) error {
	record, _, launcher := processPaths(s)
	b, err := os.ReadFile(record)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var r slots.ProcessRecord
	if json.Unmarshal(b, &r) != nil || r.Launcher != launcher {
		return fmt.Errorf("invalid slot process record")
	}
	return slots.Reap(ctx, r, s.Profile, slots.OSProcessOps{Record: record})
}
