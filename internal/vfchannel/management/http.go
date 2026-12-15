package management

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/ehmo/mj/internal/vfchannel/desktop"
	"github.com/ehmo/mj/internal/vfchannel/proxy"
	"github.com/ehmo/mj/internal/vfchannel/scheduler"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
	"path"
	"strings"
	"time"
)

type API struct {
	Store                 *store.Store
	Root                  string
	MaxSlots, MaxAccounts int
	Proxy                 proxy.Policy
	Probe                 func(context.Context, string) (any, error)
	Changed               func(context.Context, string, string) error
	Check                 func(context.Context, string) error
	Refresh               func(context.Context, string) error
	Service               *server.Service
	Worker                func(string) (server.Worker, error)
	Focus                 *desktop.Focuser
	SlotState             func(string) string
	ImageMCPURL              string
	ImageMCPToken            string
	ImageMCPClient           *http.Client
	AllowLocalSubmitFallback bool
}
type mutation struct {
	Operation string          `json:"operation_id"`
	Revision  int64           `json:"expected_revision"`
	Label     string          `json:"label"`
	Enabled   bool            `json:"enabled"`
	Priority  int             `json:"priority"`
	Proxy     string          `json:"proxy_url"`
	Action    string          `json:"action"`
	Reason    string          `json:"reason"`
	Policy    json.RawMessage `json:"policy"`
}

func (a *API) Handler(auth server.Auth) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/activity", func(w http.ResponseWriter, r *http.Request) {
		var active, submitted int
		e := a.Store.Write(r.Context(), func(t *store.Tx) error {
			return t.Row("SELECT COALESCE(sum(state IN ('queued','submitting','running','acceptance_unknown')),0),count(*) FROM calls").Scan(&active, &submitted)
		})
		if e != nil {
			a.writeMutationError(w, r, e, r.PathValue("id"))
			return
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "scope": "installation", "active_count": active, "submitted_count": submitted})
	})
	mux.HandleFunc("POST /v1/accounts/search", func(w http.ResponseWriter, r *http.Request) {
		var all []store.Account
		e := a.Store.Write(r.Context(), func(t *store.Tx) error { var e error; all, e = store.Accounts(t); return e })
		if e != nil {
			a.writeMutationError(w, r, e, r.PathValue("id"))
			return
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "accounts": a.accountViews(r.Context(), all), "max_active_slots": a.MaxSlots, "max_accounts": a.MaxAccounts, "image_mcp_ssot": a.imageMCPEnabled()})
	})
	mux.HandleFunc("GET /v1/accounts/{id}", func(w http.ResponseWriter, r *http.Request) {
		var v store.Account
		e := a.Store.Write(r.Context(), func(t *store.Tx) error { var e error; v, e = store.FindAccount(t, r.PathValue("id")); return e })
		if e == nil && v.Archived {
			e = &store.Conflict{Code: "ACCOUNT_NOT_FOUND"}
		}
		if e != nil {
			a.writeMutationError(w, r, e, r.PathValue("id"))
			return
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "account": a.accountView(r.Context(), v)})
	})
	mutate := func(kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var req mutation
			if decode(w, r, 64<<10, &req) != nil || req.Operation == "" || (kind != "create" && req.Revision < 1) {
				server.WriteError(w, &server.Error{Code: "INVALID_FIELD", Status: 422}, true)
				return
			}
			if (kind == "create" || kind == "update") && (strings.TrimSpace(req.Label) == "" || len(req.Label) > 200 || req.Priority < 1 || req.Priority > 999) {
				server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
				return
			}
			if kind == "create" {
				if _, e := a.Proxy.Validate(req.Proxy); e != nil {
					server.WriteError(w, &server.Error{Code: "PROXY_NOT_ALLOWED", Status: 422}, true)
					return
				}
			}
			id := r.PathValue("id")
			if kind == "credential" {
				if _, err := a.Proxy.Validate(req.Proxy); err != nil {
					server.WriteError(w, &store.Conflict{Code: "PROXY_NOT_ALLOWED"}, true)
					return
				}
			}
			b, _ := json.Marshal([]any{kind, id, req, r.Header.Get("X-User-Id")})
			h := sha256.Sum256(b)
			executed := false
			result, e := a.Store.Operation(r.Context(), req.Operation, kind, hex.EncodeToString(h[:]), func(t *store.Tx) (json.RawMessage, error) {
				executed = true
				var account store.Account
				var e error
				if kind == "create" {
					account, e = store.CreateAccount(t, req.Label, req.Proxy, req.Enabled, req.Priority, a.MaxSlots, a.MaxAccounts)
					id = account.ID
				} else {
					account, e = store.FindAccount(t, id)
					if e == nil && account.Archived {
						e = &store.Conflict{Code: "ACCOUNT_NOT_FOUND"}
					}
					if e == nil && account.Revision != req.Revision {
						e = &store.Conflict{Code: "REVISION_CONFLICT"}
					}
				}
				if e != nil {
					return nil, e
				}
				switch kind {
				case "update":
					e = store.UpdateAccount(t, id, req.Revision, req.Label, req.Enabled, req.Priority, a.MaxSlots)
				case "archive":
					e = store.Archive(t, id, req.Revision)
				case "credential":
					n, err := store.Pending(t, id, false)
					if err != nil {
						return nil, err
					}
					if n != 0 || len(account.Pause.Holds) == 0 {
						return nil, &store.Conflict{Code: "ACCOUNT_BUSY"}
					}
					if a.Probe == nil {
						return nil, &store.Conflict{Code: "PROXY_UNAVAILABLE"}
					}
					if _, err = a.Probe(r.Context(), req.Proxy); err != nil {
						return nil, &store.Conflict{Code: "PROXY_UNAVAILABLE"}
					}
					result, err := t.Exec("UPDATE accounts SET proxy_url=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?", req.Proxy, store.Stamp(), id, req.Revision)
					e = store.CheckCAS(result, err)
				case "policy":
					if e = store.PolicyValidate(req.Policy); e != nil {
						return nil, &store.Conflict{Code: "INVALID_FIELD"}
					}
					result, err := t.Exec("UPDATE accounts SET policy_json=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?", string(req.Policy), store.Stamp(), id, req.Revision)
					e = store.CheckCAS(result, err)
				case "takeover", "action":
					if kind == "takeover" && req.Action != "start" && req.Action != "end" {
						return nil, &store.Conflict{Code: "INVALID_FIELD"}
					}
					switch req.Action {
					case "pause":
						account.Pause.Holds["manual"] = scheduler.Cause{Actor: r.Header.Get("X-User-Id"), Since: time.Now().UTC()}
					case "resume":
						delete(account.Pause.Holds, "manual")
					case "start":
						if kind != "takeover" {
							return nil, &store.Conflict{Code: "INVALID_FIELD"}
						}
						account.Pause.Holds["human_operating"] = scheduler.Cause{Actor: r.Header.Get("X-User-Id"), Since: time.Now().UTC()}
					case "end":
						if kind != "takeover" {
							return nil, &store.Conflict{Code: "INVALID_FIELD"}
						}
						delete(account.Pause.Holds, "human_operating")
						policy, err := store.ParsePolicy(account.Policy)
						if err != nil {
							return nil, err
						}
						account.Throttle.Grace = time.Now().UTC().Add(time.Duration(policy.Grace) * time.Second)
					case "clear_block":
						if _, ok := account.Pause.Blocks[req.Reason]; !ok {
							return nil, &store.Conflict{Code: "INVALID_FIELD"}
						}
						if a.Check == nil || a.Check(r.Context(), id) != nil {
							return nil, &store.Conflict{Code: "RESUME_CHECK_FAILED"}
						}
						delete(account.Pause.Blocks, req.Reason)
					case "cooldown_clear":
						if req.Reason != "rate_limited" && req.Reason != "cloudflare_challenge" {
							return nil, &store.Conflict{Code: "INVALID_FIELD"}
						}
						delete(account.Pause.Blocks, req.Reason)
					case "counters_reset":
						account.Throttle.Count = 0
						account.Throttle.Day = time.Now().UTC().Format("2006-01-02")
						if _, e = t.Exec("UPDATE accounts SET epoch=epoch+1 WHERE id=? AND revision=?", id, req.Revision); e != nil {
							return nil, e
						}
					default:
						return nil, &store.Conflict{Code: "INVALID_FIELD"}
					}
					e = store.SavePause(t, account)
				}
				if e != nil {
					return nil, e
				}
				if e = store.Audit(t, id, r.Header.Get("X-User-Id"), kind, map[string]any{"action": req.Action}); e != nil {
					return nil, e
				}
				updated, err := store.FindAccount(t, id)
				if err != nil {
					return nil, err
				}
				return json.Marshal(map[string]any{"schema_version": 1, "account_id": id, "revision": updated.Revision, "account": updated})
			})
			if e != nil {
				a.writeMutationError(w, r, e, r.PathValue("id"))
				return
			}
			if executed && a.Changed != nil && (kind == "create" || kind == "update" || kind == "archive" || kind == "credential") {
				var saved struct {
					ID string `json:"account_id"`
				}
				_ = json.Unmarshal(result, &saved)
				if e = a.Changed(r.Context(), saved.ID, kind); e != nil {
					a.writeMutationError(w, r, e, r.PathValue("id"))
					return
				}
			}
			server.JSON(w, 200, result)
		}
	}
	mux.HandleFunc("POST /v1/accounts", mutate("create"))
	mux.HandleFunc("PATCH /v1/accounts/{id}", mutate("update"))
	mux.HandleFunc("DELETE /v1/accounts/{id}", mutate("archive"))
	mux.HandleFunc("POST /v1/accounts/{id}/action", mutate("action"))
	mux.HandleFunc("POST /v1/accounts/{id}/takeover", mutate("takeover"))
	mux.HandleFunc("PUT /v1/accounts/{id}/credential", mutate("credential"))
	mux.HandleFunc("PUT /v1/accounts/{id}/policy", mutate("policy"))
	a.extraRoutes(mux)
	a.desktopRoutes(mux)
	a.searchRoutes(mux)
	a.workbenchRoutes(mux)
	a.modelRoutes(mux)
	dashboardRegistryRoutes(mux)
	mux.Handle("/", dashboardHandler())
	return auth.Admin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if path.Clean(r.URL.Path) != r.URL.Path || strings.ContainsAny(r.URL.Path, "\\") || strings.Contains(r.URL.EscapedPath(), "%") {
			http.NotFound(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}
