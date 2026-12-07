package management

import (
	"encoding/json"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
)

func (a *API) searchRoutes(mux *http.ServeMux) {
	for _, kind := range []string{"calls", "audit"} {
		mux.HandleFunc("POST /v1/"+kind+"/search", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Account string `json:"account_id"`
				Limit   int    `json:"limit"`
				Offset  int    `json:"offset"`
			}
			if decode(w, r, 4096, &req) != nil || req.Limit < 0 || req.Limit > 200 || req.Offset < 0 {
				server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
				return
			}
			if req.Limit == 0 {
				req.Limit = 50
			}
			values := []any{}
			counts := map[string]int{}
			err := a.Store.Write(r.Context(), func(t *store.Tx) error {
				if kind == "audit" {
					rows, err := t.Query("SELECT l.id,l.at,COALESCE(l.account_id,''),COALESCE(a.label,''),l.actor,l.action,l.detail_json FROM audit_log l LEFT JOIN accounts a ON a.id=l.account_id WHERE (?='' OR l.account_id=?) ORDER BY l.id DESC LIMIT ? OFFSET ?", req.Account, req.Account, req.Limit, req.Offset)
					if err != nil {
						return err
					}
					defer rows.Close()
					for rows.Next() {
						var id int64
						var at, account, label, actor, action, detail string
						if err = rows.Scan(&id, &at, &account, &label, &actor, &action, &detail); err != nil {
							return err
						}
						values = append(values, map[string]any{"id": id, "at": at, "account_id": account, "account_label": label, "actor": actor, "action": action, "detail": json.RawMessage(detail)})
					}
					return rows.Err()
				}
				rows, err := t.Query("SELECT call_id,a.label,c.model_id,c.capability_id,c.speed,c.created_at FROM calls c JOIN accounts a ON a.id=c.account_id WHERE (?='' OR c.account_id=?) ORDER BY c.created_at DESC,c.call_id LIMIT ? OFFSET ?", req.Account, req.Account, req.Limit, req.Offset)
				if err != nil {
					return err
				}
				type entry struct{ id, label, model, capability, speed, created string }
				var ids []entry
				for rows.Next() {
					var e entry
					if err = rows.Scan(&e.id, &e.label, &e.model, &e.capability, &e.speed, &e.created); err != nil {
						rows.Close()
						return err
					}
					ids = append(ids, e)
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return err
				}
				for _, e := range ids {
					c, err := server.ReadCall(t, "call_id=?", e.id)
					if err != nil {
						return err
					}
					values = append(values, map[string]any{"call": c, "account_id": c.Account, "account_label": e.label, "model_id": e.model, "capability_id": e.capability, "speed": e.speed, "created_at": e.created})
				}
				rows, err = t.Query("SELECT state,count(*) FROM calls WHERE (?='' OR account_id=?) GROUP BY state", req.Account, req.Account)
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					var state string
					var n int
					if err = rows.Scan(&state, &n); err != nil {
						return err
					}
					counts[state] = n
				}
				return rows.Err()
			})
			if err != nil {
				server.WriteError(w, err, true)
				return
			}
			server.JSON(w, 200, map[string]any{"schema_version": 1, "items": values, "state_counts": counts})
		})
	}
}
