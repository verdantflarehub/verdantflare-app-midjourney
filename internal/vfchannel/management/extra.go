package management

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"net/http"
)

func (a *API) extraRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/accounts/{id}/refresh", func(w http.ResponseWriter, r *http.Request) {
		if a.Refresh == nil || a.Refresh(r.Context(), r.PathValue("id")) != nil {
			server.WriteError(w, &store.Conflict{Code: "RESUME_CHECK_FAILED"}, true)
			return
		}
		var account store.Account
		if err := a.Store.Write(r.Context(), func(t *store.Tx) error {
			var err error
			account, err = store.FindAccount(t, r.PathValue("id"))
			return err
		}); err != nil {
			server.WriteError(w, err, true)
			return
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "account": a.accountView(r.Context(), account)})
	})
	mux.HandleFunc("GET /v1/proxies", func(w http.ResponseWriter, r *http.Request) {
		var accounts []store.Account
		if err := a.Store.Write(r.Context(), func(t *store.Tx) error { var err error; accounts, err = store.Accounts(t); return err }); err != nil {
			server.WriteError(w, err, true)
			return
		}
		usage := map[string][]string{}
		for _, account := range accounts {
			if !account.Archived {
				raw := account.Proxy
				if raw == "" {
					raw = a.Proxy.Default
				}
				usage[raw] = append(usage[raw], account.ID)
			}
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "default": a.Proxy.Default, "allowed_hosts": a.Proxy.Hosts, "min_port": a.Proxy.MinPort, "max_port": a.Proxy.MaxPort, "accounts_by_proxy": usage})
	})
	mux.HandleFunc("POST /v1/egress/probe", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Proxy string `json:"proxy_url"`
		}
		if decode(w, r, 4096, &req) != nil {
			server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
			return
		}
		if _, err := a.Proxy.Validate(req.Proxy); err != nil {
			server.WriteError(w, &store.Conflict{Code: "PROXY_NOT_ALLOWED"}, true)
			return
		}
		if a.Probe == nil {
			server.WriteError(w, &store.Conflict{Code: "PROXY_UNAVAILABLE"}, true)
			return
		}
		result, err := a.Probe(r.Context(), req.Proxy)
		if err != nil {
			server.WriteError(w, &store.Conflict{Code: "PROXY_UNAVAILABLE"}, true)
			return
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "egress": result})
	})
	mux.HandleFunc("POST /v1/calls/{id}/reconcile", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Action    string `json:"action"`
			Job       string `json:"job_id"`
			Revision  int64  `json:"expected_revision"`
			Operation string `json:"operation_id"`
		}
		if decode(w, r, 8192, &req) != nil || req.Revision < 1 || req.Operation == "" {
			server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
			return
		}
		if a.Service == nil {
			server.WriteError(w, &store.Conflict{Code: "RECONCILE_NOT_ALLOWED"}, true)
			return
		}
		c, err := a.Service.Get(r.Context(), r.PathValue("id"), false)
		if err != nil {
			server.WriteError(w, err, true)
			return
		}

		b, _ := json.Marshal([]any{req, c.ID, r.Header.Get("X-User-Id")})
		h := sha256.Sum256(b)
		result, err := a.Service.Reconcile(r.Context(), c.ID, req.Operation, hex.EncodeToString(h[:]), req.Action, req.Job, req.Revision, func(ctx context.Context, account, job string) error {
			if a.Worker == nil {
				return &store.Conflict{Code: "RECONCILE_NOT_ALLOWED"}
			}
			worker, err := a.Worker(account)
			if err != nil {
				return err
			}
			return worker.VerifyJob(ctx, job)
		})
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
		server.JSON(w, 200, result)
	})
}
