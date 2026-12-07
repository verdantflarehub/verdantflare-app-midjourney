//go:build windows

package slots

import (
	"context"
	"fmt"
)

// Linux browser process groups and flock cannot be emulated safely on Windows.
// Offline tests inject ProcessOps; production process cleanup fails closed here.
type OSProcessOps struct{ Record string }

func (OSProcessOps) Inspect(int) (ProcessIdentity, bool, error) {
	return ProcessIdentity{}, false, fmt.Errorf("linux process inspection required")
}
func (OSProcessOps) SignalGroup(int, bool) error { return fmt.Errorf("linux process groups required") }
func (OSProcessOps) Wait(context.Context, int) error {
	return fmt.Errorf("linux process wait required")
}
func (OSProcessOps) LockProfile(string) (func(), error) {
	return nil, fmt.Errorf("linux flock required")
}
func (OSProcessOps) RemoveParentLock(string) error {
	return fmt.Errorf("linux profile cleanup required")
}
func (OSProcessOps) RemoveRecord() error { return fmt.Errorf("linux record cleanup required") }
