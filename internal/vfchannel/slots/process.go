package slots

import (
	"context"
	"fmt"
	"strings"
)

type ProcessRecord struct {
	PID      int    `json:"pid"`
	PGID     int    `json:"pgid"`
	Start    string `json:"start_ticks"`
	Launcher string `json:"launcher"`
}
type ProcessIdentity struct {
	UID            int
	PGID           int
	Start, Command string
}
type ProcessOps interface {
	Inspect(int) (ProcessIdentity, bool, error)
	SignalGroup(int, bool) error
	Wait(context.Context, int) error
	LockProfile(string) (func(), error)
	RemoveParentLock(string) error
	RemoveRecord() error
}

// Reap verifies every identity field before signaling; stale PID reuse never
// authorizes a kill. Profile cleanup additionally requires exclusive flock.
func Reap(ctx context.Context, r ProcessRecord, profile string, ops ProcessOps) error {
	if r.PID <= 1 || r.PGID <= 1 || r.Launcher == "" || r.Start == "" {
		return fmt.Errorf("invalid process record")
	}
	identity, alive, e := ops.Inspect(r.PID)
	if e != nil {
		return e
	}
	matches := identity.UID == 1000 && identity.PGID == r.PGID && identity.Start == r.Start && strings.Contains(identity.Command, r.Launcher)
	if alive && matches {
		if e = ops.SignalGroup(r.PGID, false); e != nil {
			return e
		}
		if e = ops.Wait(ctx, r.PID); e != nil {
			// Revalidate after the wait, so PID reuse during shutdown remains safe.
			current, live, err := ops.Inspect(r.PID)
			if err != nil {
				return err
			}
			if live && current == identity {
				if err = ops.SignalGroup(r.PGID, true); err != nil {
					return err
				}
				if err = ops.Wait(ctx, r.PID); err != nil {
					return err
				}
			} else if live {
				return fmt.Errorf("process identity changed")
			}
		}
	}
	unlock, e := ops.LockProfile(profile)
	if e != nil {
		return e
	}
	defer unlock()
	if e = ops.RemoveParentLock(profile); e != nil {
		return e
	}
	return ops.RemoveRecord()
}
