package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/ehmo/mj"
	"github.com/ehmo/mj/internal/vfchannel/discovery"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"os"
	"strings"
	"time"
)

func (r *channelRuntime) discovery(ctx context.Context) error {
	endpoint := os.Getenv("ETCD_ENDPOINT")
	if endpoint == "" {
		return nil
	}
	scope, instance := os.Getenv("MIDJOURNEY_SCOPE_ID"), os.Getenv("MIDJOURNEY_INSTANCE_ID")
	if scope == "" || instance == "" || strings.ContainsAny(scope+instance, "/\\") {
		return fmt.Errorf("discovery identity required")
	}
	address := os.Getenv("MIDJOURNEY_EXECUTION_URL")
	if address == "" {
		return fmt.Errorf("discovery execution URL required")
	}
	lease := discovery.New(endpoint, "", "/verdantflare/channels/v1/"+scope+"/midjourney/instances/"+instance)
	if err := lease.Authenticate(ctx, os.Getenv("ETCD_USERNAME"), os.Getenv("ETCD_PASSWORD")); err != nil {
		return err
	}
	var generation int64
	if err := r.service.Store.Write(ctx, func(t *store.Tx) error {
		_, err := t.Exec("INSERT INTO settings(key,value_json,revision,updated_at) VALUES('discovery','{}',1,?) ON CONFLICT(key) DO UPDATE SET revision=revision+1,updated_at=excluded.updated_at", store.Stamp())
		if err != nil {
			return err
		}
		return t.Row("SELECT revision FROM settings WHERE key='discovery'").Scan(&generation)
	}); err != nil {
		return err
	}
	r.workers.Add(1)
	go func() {
		defer r.workers.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		renew := time.NewTicker(60 * time.Second)
		defer renew.Stop()
		last := ""
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = lease.Close(closeCtx)
		}()
		for {
			enabled := false
			err := r.service.Store.Write(ctx, func(t *store.Tx) error {
				accounts, err := store.Accounts(t)
				if err != nil {
					return err
				}
				for _, a := range accounts {
					a.Pause.Expire(time.Now())
					if a.Enabled && !a.Archived && a.Pause.Reason() == "" && r.slots.Ready(a.ID) && !r.service.Draining.Load() {
						enabled = true
					}
				}
				return nil
			})
			state := "disabled"
			if err == nil && enabled {
				state = "enabled"
			}
			if state != last {
				var catalog any
				if r.service.Catalog != nil {
					catalog = r.service.Catalog()
				}
				raw, _ := json.Marshal(catalog)
				hash := sha256.Sum256(raw)
				value := map[string]any{"schema_version": 1, "channel_id": "midjourney", "version": mj.Version(), "execution_url": address, "service_identity": "midjourney", "generation": generation, "capabilities": discoveryCapabilities(catalog), "capabilities_digest": hex.EncodeToString(hash[:]), "state": state}
				if lease.PublishRegistration(ctx, value, "/verdantflare/channels/v1/"+scope+"/midjourney/status", state) == nil {
					last = state
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-renew.C:
				_ = lease.Renew(ctx)
				last = ""
			case <-tick.C:
			}
		}
	}()
	return nil
}

func discoveryCapabilities(doc any) any {
	if value, ok := doc.(map[string]any); ok && value["capabilities"] != nil {
		return value["capabilities"]
	}
	return []any{}
}
