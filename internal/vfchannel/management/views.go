package management

import (
	"context"
	"encoding/json"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
	"time"
)

func (a *API) accountView(ctx context.Context, account store.Account) map[string]any {
	raw, _ := json.Marshal(account)
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	account.Pause.Expire(time.Now())
	value["pause"] = account.Pause
	value["pause_reason"] = account.Pause.Reason()
	value["proxy_url"] = account.Proxy // Validated URLs never contain credentials.
	value["slot_state"] = "stopped"
	if a.SlotState != nil {
		value["slot_state"] = a.SlotState(account.ID)
	}
	counts := map[string]int{"queued": 0, "submitting": 0, "running": 0, "acceptance_unknown": 0}
	rows, err := a.Store.DB.QueryContext(ctx, "SELECT state,count(*) FROM calls WHERE account_id=? GROUP BY state", account.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var state string
			var n int
			if err = rows.Scan(&state, &n); err != nil {
				break
			}
			counts[state] = n
		}
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		value["counts_unavailable"] = true
	}
	value["state_counts"] = counts
	value["pending_count"] = counts["submitting"] + counts["running"] + counts["acceptance_unknown"]
	value["today_count"] = 0
	if account.Throttle.Day == time.Now().UTC().Format("2006-01-02") {
		value["today_count"] = account.Throttle.Count
	}
	return value
}
func (a *API) accountViews(ctx context.Context, accounts []store.Account) []map[string]any {
	values := []map[string]any{}
	for _, account := range accounts {
		if !account.Archived {
			values = append(values, a.accountView(ctx, account))
		}
	}
	return values
}
func (a *API) modelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if a.Service != nil && a.Service.Catalog != nil {
			server.JSON(w, 200, a.Service.Catalog())
			return
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "channel_id": "midjourney", "capabilities": []any{}})
	})
}
