package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ehmo/mj/internal/mjclient"
	"github.com/ehmo/mj/internal/vfchannel/browser"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/slots"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"os"
	"path/filepath"
)

type healthFailure struct {
	reason string
	cause  error
}

func (e *healthFailure) Error() string { return e.reason }
func (e *healthFailure) Unwrap() error { return e.cause }
func classifyHealth(err error) string {
	if err == nil || errors.Is(err, context.Canceled) {
		return ""
	}
	var h *healthFailure
	if errors.As(err, &h) {
		return h.reason
	}
	var auth *mjclient.AuthError
	if errors.As(err, &auth) {
		return "authorization_required"
	}
	var api *mjclient.APIError
	if errors.As(err, &api) {
		switch api.Status {
		case 401:
			return "authorization_required"
		case 403:
			return "cloudflare_challenge"
		case 429:
			return "rate_limited"
		}
		return ""
	}
	return "browser_unavailable"
}
func realWorker(b slots.Browser) (server.Worker, error) {
	c, ok := b.(*mjclient.Client)
	if !ok {
		return nil, fmt.Errorf("invalid worker")
	}
	return browser.Worker{Client: c}, nil
}
func (r *channelRuntime) inspect(ctx context.Context, a store.Account, b slots.Browser) (map[string]any, error) {
	if r.health != nil {
		return r.health(ctx, a, b)
	}
	c, ok := b.(*mjclient.Client)
	if !ok {
		return nil, fmt.Errorf("invalid client")
	}
	trace, err := r.proxy.Trace(ctx, a.Proxy)
	if err != nil {
		return nil, &healthFailure{"proxy_unavailable", err}
	}
	if err = c.EnsureSession(ctx); err != nil {
		return nil, err
	}
	account, err := c.Account(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"mj_user_id": account.UserID, "can_relax": account.CanRelax, "can_private": account.CanPrivate, "plan_type": account.PlanType, "egress_ip": trace.IP, "egress_region": trace.Region, "refreshed_at": store.Stamp()}, nil
}
func (r *channelRuntime) refresh(ctx context.Context, a store.Account, b slots.Browser) error {
	cached, err := r.inspect(ctx, a, b)
	if err != nil {
		reason := classifyHealth(err)
		fmt.Fprintf(os.Stderr, "midjourney slot %s health refresh failed (%s): %v\n", a.ID, reason, err)
		if reason != "" {
			_ = r.service.Store.PauseEvent(ctx, a.ID, reason, false, false)
		}
		return err
	}
	raw, err := json.Marshal(cached)
	if err != nil {
		return err
	}
	return r.service.Store.Write(ctx, func(t *store.Tx) error {
		current, err := store.FindAccount(t, a.ID)
		if err != nil {
			return err
		}
		// A healthy probe clears only recoverable infrastructure/session blockers.
		for _, reason := range []string{"browser_unavailable", "proxy_unavailable", "authorization_required"} {
			delete(current.Pause.Blocks, reason)
		}
		if err = store.SavePause(t, current); err != nil {
			return err
		}
		_, err = t.Exec("UPDATE accounts SET cached_json=? WHERE id=?", string(raw), a.ID)
		return err
	})
}
func (r *channelRuntime) refreshByID(ctx context.Context, id string) error {
	var a store.Account
	if err := r.service.Store.Write(ctx, func(t *store.Tx) error { var e error; a, e = store.FindAccount(t, id); return e }); err != nil {
		return err
	}
	b, ok := r.slots.Client(id)
	if !ok {
		return fmt.Errorf("slot not running")
	}
	return r.refresh(ctx, a, b)
}
func (r *channelRuntime) reclaim(a store.Account) error {
	if err := r.slots.Stop(a.ID); err != nil {
		return err
	}
	if !a.Archived {
		return nil
	}
	spec, err := r.slots.Spec(a.ID, a.Proxy, true)
	if err != nil {
		return err
	}
	for _, dir := range []string{filepath.Dir(spec.Profile), filepath.Dir(spec.Venv)} {
		st, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe slot directory")
		}
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}
func (r *channelRuntime) check(ctx context.Context, id string) error {
	b, ok := r.slots.Client(id)
	if !ok {
		return fmt.Errorf("slot not running")
	}
	a := store.Account{ID: id}
	// This checker can run inside a management write transaction. Use only a
	// snapshot read on another pooled connection; never begin a nested write.
	if err := r.service.Store.DB.QueryRowContext(ctx, "SELECT proxy_url FROM accounts WHERE id=?", id).Scan(&a.Proxy); err != nil {
		return err
	}
	_, err := r.inspect(ctx, a, b)
	return err
}
