package main

import (
	"context"
	"crypto/sha256"

	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/ehmo/mj/internal/vfchannel/browser"
	"github.com/ehmo/mj/internal/vfchannel/proxy"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/slots"
	"github.com/ehmo/mj/internal/vfchannel/store"
)

type channelRuntime struct {
	service            *server.Service
	slots              *slots.AccountSlotManager
	proxy              proxy.Policy
	workers            sync.WaitGroup
	cancel             context.CancelFunc
	health             func(context.Context, store.Account, slots.Browser) (map[string]any, error)
	makeWorker         func(slots.Browser) (server.Worker, error)
	retryDelays        []time.Duration
	pollInterval       time.Duration
	healthInterval     time.Duration
	supervisorInterval time.Duration
	launchStagger      time.Duration
	launchOnce         sync.Once
	launchSem          chan struct{}
}

func (r *channelRuntime) acquireLaunch(ctx context.Context) error {
	r.launchOnce.Do(func() { r.launchSem = make(chan struct{}, 1) })
	select {
	case r.launchSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (r *channelRuntime) releaseLaunch(ctx context.Context, settle bool) {
	if settle {
		select {
		case <-ctx.Done():
		case <-time.After(r.stagger()):
		}
	}
	<-r.launchSem
}

func newRuntime(service *server.Service, max int, root, run, shared string, p proxy.Policy) (*channelRuntime, error) {
	m, err := slots.New(max, root, run, func(ctx context.Context, s slots.Spec) (slots.Browser, error) {
		u, err := p.Validate(s.Proxy)
		if err != nil {
			return nil, &healthFailure{"proxy_unavailable", err}
		}
		s.Proxy = u.String()
		if err = p.Probe(ctx, s.Proxy); err != nil {
			return nil, &healthFailure{"proxy_unavailable", err}
		}
		h := sha256.Sum256([]byte(s.ID))
		f := browser.Fingerprint{OS: "windows", Width: 1580 + int(h[0]%20), Height: 880 + int(h[1]%20), Locale: "en-US", Timezone: "Asia/Singapore", Vendor: "Google Inc. (NVIDIA)", Renderer: "ANGLE (NVIDIA, NVIDIA GeForce GTX 980 Direct3D11 vs_5_0 ps_5_0), or similar", Fonts: []string{"Arial", "Noto Sans CJK SC"}}
		return browser.Launch(ctx, s, f, shared)
	})
	if err != nil {
		return nil, err
	}
	service.Ready = m.Ready
	return &channelRuntime{service: service, slots: m, proxy: p}, nil
}
func (r *channelRuntime) start(ctx context.Context) {
	ctx, r.cancel = context.WithCancel(ctx)
	r.workers.Add(1)
	go func() {
		defer r.workers.Done()
		interval := r.supervisorInterval
		if interval <= 0 {
			interval = time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		type running struct {
			cancel context.CancelFunc
			done   chan struct{}
			proxy  string
		}
		active := map[string]running{}
		lastCleanup := time.Time{}
		for {
			if time.Since(lastCleanup) > time.Hour {
				_ = r.service.CleanExpired(ctx, time.Now())
				lastCleanup = time.Now()
			}
			var accounts []store.Account
			err := r.service.Store.Write(ctx, func(t *store.Tx) error { var err error; accounts, err = store.Accounts(t); return err })
			if err == nil {
				// Pending disabled accounts retain polling before new active launches.
				sort.SliceStable(accounts, func(i, j int) bool { return !accounts[i].Enabled && accounts[j].Enabled })
				for _, a := range accounts {
					var pending int
					if err = r.service.Store.Write(ctx, func(t *store.Tx) error { var e error; pending, e = store.Pending(t, a.ID, false); return e }); err != nil {
						continue
					}
					if old, ok := active[a.ID]; ok {
						if a.Archived || (!a.Enabled && pending == 0) || old.proxy != a.Proxy {
							old.cancel()
							select {
							case <-ctx.Done():
								return
							case <-old.done:
							}
							delete(active, a.ID)
						} else {
							select {
							case <-old.done:
								delete(active, a.ID)
							default:
								r.slots.SetReadonly(a.ID, !a.Enabled)
								continue
							}
						}
					}
					if a.Archived || (!a.Enabled && pending == 0) {
						_ = r.reclaim(a)
						continue
					}
					child, stop := context.WithCancel(ctx)
					done := make(chan struct{})
					active[a.ID] = running{stop, done, a.Proxy}
					r.workers.Add(1)
					go func(a store.Account) { defer r.workers.Done(); defer close(done); r.runAccount(child, a) }(a)
					// Stagger creation; context cancellation still interrupts promptly.
					select {
					case <-ctx.Done():
						return
					case <-time.After(r.stagger()):
					}
				}
				_ = r.service.ReassignQueued(ctx)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
func (r *channelRuntime) runAccount(ctx context.Context, a store.Account) {
	started := false
	delays := r.retryDelays
	if delays == nil {
		delays = []time.Duration{0, 5 * time.Second, 15 * time.Second, 45 * time.Second}
	}
	for _, delay := range delays {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		if err := r.acquireLaunch(ctx); err != nil {
			return
		}
		err := r.slots.Start(ctx, a.ID, a.Proxy, !a.Enabled)
		r.releaseLaunch(ctx, err == nil)
		if err == nil {
			started = true
			break
		}
		fmt.Fprintf(os.Stderr, "midjourney slot %s start attempt failed: %v\n", a.ID, err)
		if reason := classifyHealth(err); reason != "" {
			_ = r.service.Store.PauseEvent(ctx, a.ID, reason, false, false)
		}
	}
	if !started {
		return
	}
	defer r.slots.Stop(a.ID)
	client, ok := r.slots.Client(a.ID)
	if !ok {
		return
	}
	factory := r.makeWorker
	if factory == nil {
		factory = realWorker
	}
	w, err := factory(client)
	if err != nil {
		return
	}
	refresh := func() bool { return classifyHealth(r.refresh(ctx, a, client)) == "browser_unavailable" }
	if refresh() {
		return
	}
	hi := r.healthInterval
	if hi <= 0 {
		hi = 5 * time.Minute
	}
	pi := r.pollInterval
	if pi <= 0 {
		pi = 5 * time.Second
	}
	health := time.NewTicker(hi)
	defer health.Stop()
	poll := time.NewTicker(pi)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-health.C:
			if refresh() {
				return
			}
		case <-poll.C:
			_ = r.service.StepAccount(ctx, a.ID, w)
		}
	}
}
func (r *channelRuntime) close(ctx context.Context) error {
	r.service.Draining.Store(true)
	if r.cancel != nil {
		r.cancel()
	}
	grace, cancel := context.WithTimeout(ctx, 40*time.Second)
	err := r.slots.Shutdown(grace)
	cancel()
	if err != nil {
		var accounts []store.Account
		if e := r.service.Store.Write(ctx, func(t *store.Tx) error { var e error; accounts, e = store.Accounts(t); return e }); e == nil {
			var wg sync.WaitGroup
			for _, a := range accounts {
				spec, e := r.slots.Spec(a.ID, a.Proxy, !a.Enabled)
				if e != nil {
					continue
				}
				wg.Add(1)
				go func() { defer wg.Done(); _ = browser.ReapRecordedSlot(ctx, spec) }()
			}
			wg.Wait()
		}
	}
	done := make(chan struct{})
	go func() { r.workers.Wait(); close(done) }()
	select {
	case <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func runtimePaths(root string) (string, string) {
	return filepath.Join(root, "runtime"), "/opt/camoufox/venv"
}
func (r *channelRuntime) worker(id string) (server.Worker, error) {
	b, ok := r.slots.Client(id)
	if !ok {
		return nil, fmt.Errorf("slot not running")
	}
	factory := r.makeWorker
	if factory == nil {
		factory = realWorker
	}
	return factory(b)
}

func (r *channelRuntime) stagger() time.Duration {
	if r.launchStagger > 0 {
		return r.launchStagger
	}
	return 5 * time.Second
}
