package slots

import (
	"context"
	"fmt"
	"github.com/ehmo/mj/internal/vfchannel/desktop"
	"path/filepath"
	"sync"
	"time"
)

type Browser interface{ Close() error }
type Factory func(context.Context, Spec) (Browser, error)
type Spec struct {
	ID, Profile, Venv, Fingerprint, Class, Proxy string
	Readonly                                     bool
}
type slot struct {
	spec       Spec
	state      string
	browser    Browser
	generation uint64
	done       chan struct{}
	closeErr   error
	launched   chan struct{}
}
type AccountSlotManager struct {
	mu        sync.RWMutex
	slots     map[string]*slot
	max       int
	root, run string
	factory   Factory
	closed    bool
	launches  sync.WaitGroup
}

func New(max int, root, run string, f Factory) (*AccountSlotManager, error) {
	if max == 0 {
		max = 4
	}
	if max < 1 || max > 6 {
		return nil, fmt.Errorf("invalid active slot limit")
	}
	return &AccountSlotManager{slots: map[string]*slot{}, max: max, root: root, run: run, factory: f}, nil
}
func (m *AccountSlotManager) Spec(id, proxy string, readonly bool) (Spec, error) {
	if !desktop.ID.MatchString(id) {
		return Spec{}, fmt.Errorf("invalid account id")
	}
	return Spec{id, filepath.Join(m.root, "accounts", id, "profile"), filepath.Join(m.run, "slots", id, "venv"), filepath.Join(m.root, "accounts", id, "fingerprint.json"), "mj-" + id, proxy, readonly}, nil
}
func (m *AccountSlotManager) Start(ctx context.Context, id, proxy string, readonly bool) error {
	spec, err := m.Spec(id, proxy, readonly)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fmt.Errorf("draining")
	}
	if old := m.slots[id]; old != nil {
		if old.closeErr != nil {
			m.mu.Unlock()
			return fmt.Errorf("previous close failed")
		}
		if old.state == "stopping" {
			m.mu.Unlock()
			return fmt.Errorf("slot stopping")
		}
		if old.browser != nil {
			old.spec.Readonly = readonly
			if readonly {
				old.state = "readonly"
			} else {
				old.state = "ready"
			}
			m.mu.Unlock()
			return nil
		}
		if old.state == "starting" {
			m.mu.Unlock()
			return nil
		}
	}
	active := 0
	for _, s := range m.slots {
		if s.state == "starting" || s.browser != nil {
			active++
		}
	}
	if active >= m.max {
		m.mu.Unlock()
		return fmt.Errorf("slot_limit")
	}
	s := &slot{spec: spec, state: "starting", launched: make(chan struct{})}
	m.slots[id] = s
	m.launches.Add(1)
	m.mu.Unlock()
	defer m.launches.Done()
	defer close(s.launched)
	b, err := m.factory(ctx, spec)
	m.mu.Lock()
	if m.closed || m.slots[id] != s || s.state == "stopping" {
		m.mu.Unlock()
		if b != nil {
			b.Close()
		}
		return fmt.Errorf("slot cancelled")
	}
	if err != nil {
		s.state = "crashed"
		m.mu.Unlock()
		if b != nil {
			_ = b.Close()
		}
		return err
	}
	if b == nil {
		s.state = "crashed"
		m.mu.Unlock()
		return fmt.Errorf("nil browser")
	}
	s.browser = b
	if readonly {
		s.state = "readonly"
	} else {
		s.state = "ready"
	}
	m.mu.Unlock()
	return nil
}
func (m *AccountSlotManager) Ready(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.slots[id]
	return s != nil && s.state == "ready"
}
func (m *AccountSlotManager) SetReadonly(id string, readonly bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.slots[id]; s != nil && s.browser != nil && (s.state == "ready" || s.state == "readonly") {
		s.spec.Readonly = readonly
		if readonly {
			s.state = "readonly"
		} else {
			s.state = "ready"
		}
	}
}
func (m *AccountSlotManager) State(id string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.slots[id]
	if s == nil {
		return "stopped"
	}
	return s.state
}
func (m *AccountSlotManager) Client(id string) (Browser, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.slots[id]
	if s == nil || s.browser == nil || (s.state != "ready" && s.state != "readonly") {
		return nil, false
	}
	return s.browser, true
}
func (m *AccountSlotManager) Stop(id string) error {
	m.mu.Lock()
	s := m.slots[id]
	if s == nil {
		m.mu.Unlock()
		return nil
	}
	if s.state == "stopping" {
		done := s.done
		m.mu.Unlock()
		<-done
		return s.closeErr
	}
	s.state = "stopping"
	s.done = make(chan struct{})
	m.mu.Unlock()
	var err error
	<-s.launched
	if s.browser != nil {
		err = s.browser.Close()
	}
	m.mu.Lock()
	s.closeErr = err
	if err == nil {
		delete(m.slots, id)
	} else {
		s.state = "crashed"
	}
	close(s.done)
	m.mu.Unlock()
	return err
}
func (m *AccountSlotManager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	list := make([]string, 0, len(m.slots))
	for id := range m.slots {
		list = append(list, id)
	}
	m.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		var wg sync.WaitGroup
		failures := make(chan error, len(list))
		for _, id := range list {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				if err := m.Stop(id); err != nil {
					failures <- err
				}
			}(id)
		}
		wg.Wait()
		m.launches.Wait()
		close(failures)
		var failure error
		for err := range failures {
			failure = err
		}
		done <- failure
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (m *AccountSlotManager) Rebuild(ctx context.Context, id, proxy string, readonly bool) error {
	if err := m.Stop(id); err != nil {
		return err
	}
	var err error
	for _, d := range []time.Duration{5, 15, 45} {
		timer := time.NewTimer(d * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if err = m.Start(ctx, id, proxy, readonly); err == nil {
			return nil
		}
	}
	return err
}
