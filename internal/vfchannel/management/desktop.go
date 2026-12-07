package management

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/ehmo/mj/internal/vfchannel/scheduler"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
	"time"
)

func (a *API) desktopRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/desktop", func(w http.ResponseWriter, r *http.Request) {
		var raw string
		var rev int64
		if err := a.Store.DB.QueryRowContext(r.Context(), "SELECT value_json,revision FROM settings WHERE key='desktop'").Scan(&raw, &rev); err != nil {
			server.WriteError(w, err, true)
			return
		}
		var value map[string]any
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			server.WriteError(w, err, true)
			return
		}
		for _, key := range []string{"focus_account_id", "opened_by", "opened_at"} {
			if value[key] == nil {
				value[key] = ""
			}
		}
		value["schema_version"] = 1
		value["revision"] = rev
		server.JSON(w, 200, value)
	})
	mutate := func(action string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Operation string `json:"operation_id"`
				Revision  int64  `json:"expected_revision"`
				Account   string `json:"account_id"`
				Pause     *bool  `json:"pause_queue"`
			}
			if decode(w, r, 8192, &req) != nil || req.Operation == "" || req.Revision < 1 {
				server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
				return
			}
			id := r.PathValue("id")
			if id == "" {
				id = req.Account
			}
			b, _ := json.Marshal([]any{action, id, req, r.Header.Get("X-User-Id")})
			h := sha256.Sum256(b)
			result, err := a.Store.Operation(r.Context(), req.Operation, "desktop_"+action, hex.EncodeToString(h[:]), func(t *store.Tx) (json.RawMessage, error) {
				var raw string
				var rev int64
				if err := t.Row("SELECT value_json,revision FROM settings WHERE key='desktop'").Scan(&raw, &rev); err != nil {
					return nil, err
				}
				var value map[string]any
				if err := json.Unmarshal([]byte(raw), &value); err != nil {
					return nil, err
				}
				var account store.Account
				if action == "focus" {
					var err error
					account, err = store.FindAccount(t, id)
					if err != nil {
						return nil, err
					}
					if account.Archived {
						return nil, &store.Conflict{Code: "ACCOUNT_NOT_FOUND"}
					}
					if account.Revision != req.Revision {
						return nil, &store.Conflict{Code: "REVISION_CONFLICT"}
					}
				} else if rev != req.Revision {
					return nil, &store.Conflict{Code: "REVISION_CONFLICT"}
				}
				count := 0
				if action == "focus" || id != "" && action == "open" {
					if a.Focus == nil {
						return nil, &store.Conflict{Code: "SLOT_NOT_RUNNING"}
					}
					if err := a.Focus.Focus(r.Context(), id, func(n int) error { count = n; return nil }); err != nil {
						return nil, &store.Conflict{Code: err.Error()}
					}
					value["focus_account_id"] = id
				}
				value["open"] = action != "close"
				if action == "close" {
					value["focus_account_id"] = ""
				}
				if action != "close" {
					value["opened_by"] = r.Header.Get("X-User-Id")
					value["opened_at"] = store.Stamp()
				}
				if action == "focus" && (req.Pause == nil || *req.Pause) {
					account.Pause.Holds["human_operating"] = scheduler.Cause{Actor: r.Header.Get("X-User-Id"), Since: time.Now().UTC()}
					if err := store.SavePause(t, account); err != nil {
						return nil, err
					}
				}
				b, err := json.Marshal(value)
				if err != nil {
					return nil, err
				}
				result, err := t.Exec("UPDATE settings SET value_json=?,revision=revision+1,updated_at=? WHERE key='desktop' AND revision=?", string(b), store.Stamp(), rev)
				if err = store.CheckCAS(result, err); err != nil {
					return nil, err
				}
				if err = store.Audit(t, id, r.Header.Get("X-User-Id"), "desktop_"+action, map[string]any{"window_count": count}); err != nil {
					return nil, err
				}
				for _, key := range []string{"focus_account_id", "opened_by", "opened_at"} {
					if value[key] == nil {
						value[key] = ""
					}
				}
				value["schema_version"] = 1
				value["revision"] = rev + 1
				value["window_count"] = count
				value["focused_account_id"] = id
				return json.Marshal(value)
			})
			if err != nil {
				server.WriteError(w, err, true)
				return
			}
			server.JSON(w, 200, result)
		}
	}
	mux.HandleFunc("POST /v1/desktop/open", mutate("open"))
	mux.HandleFunc("POST /v1/desktop/close", mutate("close"))
	mux.HandleFunc("POST /v1/accounts/{id}/desktop/focus", mutate("focus"))
}
