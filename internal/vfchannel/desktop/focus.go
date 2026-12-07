package desktop

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var ID = regexp.MustCompile(`^(default|acct_[0-9a-f]{8})$`)

type Runner func(context.Context, string) (string, error)
type Focuser struct {
	gate chan struct{}
	Run  Runner
}

func New(script string) *Focuser {
	return &Focuser{make(chan struct{}, 1), func(ctx context.Context, id string) (string, error) {
		b, e := exec.CommandContext(ctx, script, id).Output()
		if e != nil {
			if x, ok := e.(*exec.ExitError); ok && x.ExitCode() == 3 {
				return "", fmt.Errorf("SLOT_NOT_RUNNING")
			}
			return "", fmt.Errorf("DESKTOP_FOCUS_FAILED")
		}
		return string(b), nil
	}}
}

// Commit runs while holding the focus lock and only after verified success.
func (f *Focuser) Focus(ctx context.Context, id string, commit func(int) error) error {
	if !ID.MatchString(id) {
		return fmt.Errorf("INVALID_FIELD")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	select {
	case f.gate <- struct{}{}:
		defer func() { <-f.gate }()
	case <-ctx.Done():
		return fmt.Errorf("DESKTOP_FOCUS_FAILED")
	}
	out, err := f.Run(ctx, id)
	if err != nil {
		return err
	}
	prefix := "focused mj-" + id + " windows="
	if !strings.HasPrefix(out, prefix) {
		return fmt.Errorf("DESKTOP_FOCUS_FAILED")
	}
	count, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(out, prefix)))
	if err != nil || count < 1 {
		return fmt.Errorf("DESKTOP_FOCUS_FAILED")
	}
	return commit(count)
}
