package management

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
)

func parseCallTimestamp(raw string) (time.Time, error) {
	if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return ts, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func callCleanupKind(state, createdAt string, galleryHidden, outputCount int, now time.Time) string {
	if galleryHidden != 0 {
		return ""
	}
	if (state == "failed" || state == "rejected" || state == "cancelled") && outputCount == 0 {
		return "failed"
	}
	if state == "acceptance_unknown" {
		return "review"
	}
	if state == "queued" || state == "submitting" || state == "running" {
		if created, err := parseCallTimestamp(createdAt); err == nil && now.Sub(created) >= 30*time.Minute {
			return "review"
		}
	}
	return ""
}

func (a *API) searchRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/audit/search", func(w http.ResponseWriter, r *http.Request) {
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
		})
		if err != nil {
			server.WriteError(w, err, true)
			return
		}
		server.JSON(w, 200, map[string]any{"schema_version": 1, "items": values, "state_counts": counts})
	})

	mux.HandleFunc("POST /v1/calls/search", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Account       string `json:"account_id"`
			Model         string `json:"model_id"`
			State         string `json:"state"`
			Query         string `json:"query"`
			Limit         int    `json:"limit"`
			Offset        int    `json:"offset"`
			ExcludeHidden bool   `json:"exclude_hidden"`
		}
		if decode(w, r, 4096, &req) != nil || req.Limit < 0 || req.Limit > 200 || req.Offset < 0 {
			server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
			return
		}
		accountFilter := strings.TrimSpace(req.Account)
		if accountFilter == "all" {
			accountFilter = ""
		}
		modelFilter := strings.TrimSpace(req.Model)
		if modelFilter == "all" {
			modelFilter = ""
		}
		stateFilter := strings.TrimSpace(req.State)
		if req.ExcludeHidden && a.imageMCPEnabled() {
			switch stateFilter {
			case "", "all", "active", "review", "queued", "submitting", "running", "succeeded", "failed", "acceptance_unknown", "cancelled":
			default:
				server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
				return
			}
			a.handleImageMCPCallsSearch(w, r, accountFilter, modelFilter, stateFilter, req.Query, req.Limit, req.Offset)
			return
		}
		if req.Limit == 0 {
			req.Limit = 50
		}
		stateClause := "1=1"
		var stateArgs []any
		switch stateFilter {
		case "", "all":
		case "active":
			stateClause = "c.state IN ('queued','submitting','running','acceptance_unknown')"
		case "queued", "submitting", "running", "succeeded", "failed", "acceptance_unknown", "cancelled":
			stateClause = "c.state=?"
			stateArgs = append(stateArgs, stateFilter)
		default:
			server.WriteError(w, &store.Conflict{Code: "INVALID_FIELD"}, true)
			return
		}

		hiddenClause := "1=1"
		if req.ExcludeHidden {
			hiddenClause = "c.gallery_hidden=0"
		}

		values := []any{}
		counts := map[string]int{}
		now := time.Now().UTC()
		err := a.Store.Write(r.Context(), func(t *store.Tx) error {
			query := "SELECT c.call_id,a.label,c.model_id,c.capability_id,c.speed,c.created_at,c.source,c.params_json,c.budget_estimate,c.settlement_amount,c.gallery_hidden,COALESCE(pv.prompt,'') FROM calls c JOIN accounts a ON a.id=c.account_id LEFT JOIN prompt_vault pv ON pv.call_id=c.call_id WHERE (?='' OR c.account_id=?) AND (?='' OR c.model_id=?) AND " + hiddenClause + " AND " + stateClause + " ORDER BY c.created_at DESC,c.call_id LIMIT ? OFFSET ?"
			args := []any{accountFilter, accountFilter, modelFilter, modelFilter}
			args = append(args, stateArgs...)
			args = append(args, req.Limit, req.Offset)
			rows, err := t.Query(query, args...)
			if err != nil {
				return err
			}
			type entry struct {
				id, label, model, capability, speed, created, source, paramsJSON, estimate, settlement, prompt string
				galleryHidden                                                                                  int
			}
			var entries []entry
			for rows.Next() {
				var e entry
				if err = rows.Scan(&e.id, &e.label, &e.model, &e.capability, &e.speed, &e.created, &e.source, &e.paramsJSON, &e.estimate, &e.settlement, &e.galleryHidden, &e.prompt); err != nil {
					rows.Close()
					return err
				}
				entries = append(entries, e)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			for _, e := range entries {
				c, err := server.ReadCall(t, "call_id=?", e.id)
				if err != nil {
					return err
				}
				inputs := []map[string]any{}
				inRows, err := t.Query("SELECT ordinal,role,path FROM call_inputs WHERE call_id=? ORDER BY ordinal,role", e.id)
				if err != nil {
					return err
				}
				for inRows.Next() {
					var ord int
					var role, fileName string
					if err = inRows.Scan(&ord, &role, &fileName); err != nil {
						inRows.Close()
						return err
					}
					inputs = append(inputs, map[string]any{
						"ordinal": ord,
						"role":    role,
						"mime":    mimeFromFilename(fileName),
					})
				}
				err = inRows.Err()
				inRows.Close()
				if err != nil {
					return err
				}
				values = append(values, map[string]any{
					"call":           c,
					"account_id":     c.Account,
					"account_label":  e.label,
					"model_id":       e.model,
					"capability_id":  e.capability,
					"speed":          e.speed,
					"created_at":     e.created,
					"prompt":         e.prompt,
					"params":         summarizeCallParams(e.paramsJSON, e.capability, e.speed, e.source, e.estimate, e.settlement),
					"inputs":         inputs,
					"gallery_hidden": e.galleryHidden != 0,
					"cleanup_kind":   callCleanupKind(c.State, e.created, e.galleryHidden, len(c.Outputs), now),
				})
			}
			rows, err = t.Query("SELECT c.state,count(*) FROM calls c WHERE (?='' OR c.account_id=?) AND (?='' OR c.model_id=?) AND "+hiddenClause+" GROUP BY c.state", accountFilter, accountFilter, modelFilter, modelFilter)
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

func mimeFromFilename(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	default:
		return "image/png"
	}
}

func summarizeCallParams(rawJSON, capability, speed, source, estimate, settlement string) map[string]any {
	var raw map[string]any
	_ = json.Unmarshal([]byte(rawJSON), &raw)
	mode := "generate"
	if m, ok := raw["mode"].(string); ok && (m == "generate" || m == "edit" || m == "inpaint") {
		mode = m
	} else if strings.HasSuffix(capability, ".edit") {
		mode = "edit"
	} else if strings.HasSuffix(capability, ".inpaint") {
		mode = "inpaint"
	}
	ar := "1:1"
	if v, ok := raw["ar"].(string); ok && strings.TrimSpace(v) != "" {
		ar = strings.TrimSpace(v)
	} else if v, ok := raw["aspect_ratio"].(string); ok && strings.TrimSpace(v) != "" {
		ar = strings.TrimSpace(v)
	}
	if source == "" {
		source = "image-mcp"
	}
	out := map[string]any{
		"mode":         mode,
		"source":       source,
		"aspect_ratio": ar,
		"speed":        speed,
		"raw":          raw["raw"] == true,
		"thinking":     raw["thinking"] == true,
	}
	for _, numKey := range []string{"stylize", "weird", "chaos", "sw"} {
		if v, ok := raw[numKey]; ok && v != nil {
			out[numKey] = v
		}
	}
	for _, strKey := range []string{"sref", "no", "personalize"} {
		if v, ok := raw[strKey].(string); ok && strings.TrimSpace(v) != "" {
			out[strKey] = strings.TrimSpace(v)
		}
	}
	if settlement != "" {
		out["gpu_minutes"] = settlement
	} else if estimate != "" {
		out["gpu_minutes"] = estimate
	}
	return out
}
