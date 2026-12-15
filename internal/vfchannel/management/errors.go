package management

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/ehmo/mj/internal/vfchannel/server"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"io"
	"net/http"
)

func decode(w http.ResponseWriter, r *http.Request, limit int64, out any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err = d.Decode(out); err != nil {
		return err
	}
	if err = d.Decode(new(any)); err != io.EOF {
		return errors.New("trailing JSON")
	}
	return nil
}
func (a *API) writeMutationError(w http.ResponseWriter, r *http.Request, err error, id string) {
	var c *store.Conflict
	if !errors.As(err, &c) || (c.Code != "REVISION_CONFLICT" && c.Code != "ACCOUNT_BUSY" && c.Code != "RESUME_CHECK_FAILED") {
		server.WriteError(w, err, true)
		return
	}
	detail := map[string]any{"code": c.Code}
	if c.Code == "RESUME_CHECK_FAILED" {
		detail["reason"] = "health_check_failed"
	}
	if id != "" {
		var revision int64
		if e := a.Store.DB.QueryRowContext(r.Context(), "SELECT revision FROM accounts WHERE id=?", id).Scan(&revision); e == nil {
			detail["revision"] = revision
		}
		if c.Code == "ACCOUNT_BUSY" {
			counts := map[string]int{}
			rows, e := a.Store.DB.QueryContext(r.Context(), "SELECT state,count(*) FROM calls WHERE account_id=? GROUP BY state", id)
			if e == nil {
				defer rows.Close()
				for rows.Next() {
					var state string
					var n int
					if rows.Scan(&state, &n) == nil {
						counts[state] = n
					}
				}
			}
			detail["state_counts"] = counts
		}
	}
	server.JSON(w, 409, map[string]any{"schema_version": 1, "code": c.Code, "error": detail})
}
