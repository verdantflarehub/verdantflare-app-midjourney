//go:build linux

package slots

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// OSProcessOps only touches the explicitly bound slot record and profile.
type OSProcessOps struct{ Record string }

func (o OSProcessOps) Inspect(pid int) (ProcessIdentity, bool, error) {
	if pid <= 1 {
		return ProcessIdentity{}, false, fmt.Errorf("invalid pid")
	}
	base := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(base, "stat"))
	if os.IsNotExist(err) {
		return ProcessIdentity{}, false, nil
	}
	if err != nil {
		return ProcessIdentity{}, false, err
	}
	// comm may contain spaces and parentheses; fields after its final ')' start at field 3.
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return ProcessIdentity{}, false, fmt.Errorf("invalid proc stat")
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 20 {
		return ProcessIdentity{}, false, fmt.Errorf("short proc stat")
	}
	if fields[0] == "Z" {
		return ProcessIdentity{}, false, nil
	}
	pgid, err := strconv.Atoi(fields[2])
	if err != nil {
		return ProcessIdentity{}, false, err
	}
	info, err := os.Stat(base)
	if err != nil {
		return ProcessIdentity{}, false, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ProcessIdentity{}, false, fmt.Errorf("missing process uid")
	}
	cmd, err := os.ReadFile(filepath.Join(base, "cmdline"))
	if err != nil {
		return ProcessIdentity{}, false, err
	}
	return ProcessIdentity{UID: int(st.Uid), PGID: pgid, Start: fields[19], Command: strings.ReplaceAll(string(cmd), "\x00", " ")}, true, nil
}
func (o OSProcessOps) SignalGroup(pgid int, force bool) error {
	if pgid <= 1 || pgid == syscall.Getpgrp() {
		return fmt.Errorf("unsafe process group")
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
func (o OSProcessOps) Wait(ctx context.Context, pid int) error {
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, alive, err := o.Inspect(pid)
		if err != nil {
			return err
		}
		if !alive {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("process exit timeout")
		case <-ticker.C:
		}
	}
}
func (o OSProcessOps) LockProfile(profile string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(profile, ".gomoufox.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}
func (o OSProcessOps) RemoveParentLock(profile string) error {
	return removeIfExists(filepath.Join(profile, "parent.lock"))
}
func (o OSProcessOps) RemoveRecord() error { return removeIfExists(o.Record) }
func removeIfExists(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
