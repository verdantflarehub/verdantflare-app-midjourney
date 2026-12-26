// Package store owns installation-scoped durable state. All writes use an
// IMMEDIATE transaction, including idempotency, CAS and quota admission.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"net/url"
	"path/filepath"
	"time"
)

//go:embed schema.sql
var schema string

type Store struct {
	DB           *sql.DB
	Organization string
}
type Tx struct {
	c   *sql.Conn
	ctx context.Context
}

func (t *Tx) Exec(q string, args ...any) (sql.Result, error) {
	return t.c.ExecContext(t.ctx, q, args...)
}
func (t *Tx) Row(q string, args ...any) *sql.Row { return t.c.QueryRowContext(t.ctx, q, args...) }
func (t *Tx) Query(q string, args ...any) (*sql.Rows, error) {
	return t.c.QueryContext(t.ctx, q, args...)
}

func ensureGalleryHiddenColumn(t *Tx) error {
	colRows, err := t.Query("PRAGMA table_info(calls)")
	if err != nil {
		return err
	}
	hasGalleryHidden := false
	for colRows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt sql.NullString
		if err = colRows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			colRows.Close()
			return err
		}
		if name == "gallery_hidden" {
			hasGalleryHidden = true
		}
	}
	err = colRows.Err()
	colRows.Close()
	if err != nil {
		return err
	}
	if !hasGalleryHidden {
		_, err = t.Exec("ALTER TABLE calls ADD COLUMN gallery_hidden INTEGER NOT NULL DEFAULT 0")
		return err
	}
	return nil
}

func Open(ctx context.Context, path, organization string) (*Store, error) {
	if organization == "" {
		return nil, fmt.Errorf("binding organization required")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(absolute)
	// A drive letter belongs to the URI path, never its authority. SQLite
	// expects file:///C:/... on Windows, not file://C:/....
	if !filepath.IsAbs(uriPath) || (len(uriPath) > 1 && uriPath[1] == ':') {
		uriPath = "/" + uriPath
	}
	u := url.URL{Scheme: "file", Path: uriPath}
	q := u.Query()
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	s := &Store{db, organization}
	err = s.Write(ctx, func(t *Tx) error {
		if _, err := t.Exec(schema); err != nil {
			return err
		}
		if err := ensureGalleryHiddenColumn(t); err != nil {
			return err
		}
		if _, err := t.Exec("UPDATE prompt_vault SET expires_at=NULL WHERE expires_at IS NOT NULL"); err != nil {
			return err
		}
		// Additional indexes enforce constraints independently of application code.
		if _, err := t.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS calls_resubmit_once ON calls(resubmit_of) WHERE resubmit_of IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS calls_job_once ON calls(account_id,provider_job_id) WHERE provider_job_id <> '';`); err != nil {
			return err
		}
		var binding string
		err := t.Row("SELECT value_json FROM settings WHERE key='binding'").Scan(&binding)
		if errors.Is(err, sql.ErrNoRows) {
			b, _ := json.Marshal(map[string]string{"organization_id": organization})
			_, err = t.Exec("INSERT INTO settings(key,value_json,updated_at) VALUES('binding',?,?)", string(b), Stamp())
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			var b map[string]string
			if json.Unmarshal([]byte(binding), &b) != nil || b["organization_id"] != organization {
				return fmt.Errorf("binding mismatch")
			}
		}
		_, err = t.Exec(`INSERT INTO accounts(id,label,policy_json,created_at,updated_at)
SELECT 'default','默认账号',?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM accounts)`, DefaultPolicy, Stamp(), Stamp())
		if err != nil {
			return err
		}
		// A process restart must never reopen a previously authorized desktop.
		_, err = t.Exec(`INSERT INTO settings(key,value_json,updated_at) VALUES('desktop','{"open":false}',?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,revision=revision+1,updated_at=excluded.updated_at`, Stamp())
		return err
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	// Check distinct pooled connections, not the same recycled one eight times.
	var conns []*sql.Conn
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()
	for i := 0; i < 8; i++ {
		c, e := db.Conn(ctx)
		if e != nil {
			db.Close()
			return nil, e
		}
		conns = append(conns, c)
		var enabled int
		if e = c.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); e != nil || enabled != 1 {
			db.Close()
			return nil, fmt.Errorf("foreign key check failed")
		}
	}
	return s, nil
}

// View uses a deferred snapshot without taking the writer reservation.
func (s *Store) View(ctx context.Context, fn func(*Tx) error) error {
	c, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err = c.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer c.ExecContext(context.Background(), "ROLLBACK")
	return fn(&Tx{c, ctx})
}

func (s *Store) Write(ctx context.Context, fn func(*Tx) error) error {
	c, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err = c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer c.ExecContext(context.Background(), "ROLLBACK")
	if err = fn(&Tx{c, ctx}); err != nil {
		return err
	}
	_, err = c.ExecContext(ctx, "COMMIT")
	return err
}
func Stamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }

const DefaultPolicy = `{"min_submit_gap_seconds":12,"daily_submit_limit":100,"max_inflight_jobs":3,"allow_turbo":false,"on_submission_unknown":"pause","post_takeover_grace_seconds":60,"rate_limit_pause_threshold":3,"cooldown_minutes":0,"default_speed":"fast"}`

type Conflict struct{ Code string }

func (e *Conflict) Error() string { return e.Code }
func CheckCAS(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return &Conflict{"REVISION_CONFLICT"}
	}
	return nil
}

// Operation atomically saves the first result with its business mutation.
func (s *Store) Operation(ctx context.Context, id, kind, hash string, fn func(*Tx) (json.RawMessage, error)) (json.RawMessage, error) {
	if id == "" {
		return nil, &Conflict{"INVALID_FIELD"}
	}
	var result json.RawMessage
	err := s.Write(ctx, func(t *Tx) error {
		var oldHash, org, oldKind, body string
		err := t.Row("SELECT request_hash,organization_id,kind,result_json FROM operations WHERE operation_id=?", id).Scan(&oldHash, &org, &oldKind, &body)
		if err == nil {
			if oldHash != hash || org != s.Organization || oldKind != kind {
				return &Conflict{"IDEMPOTENCY_CONFLICT"}
			}
			result = json.RawMessage(body)
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		result, err = fn(t)
		if err != nil {
			return err
		}
		_, err = t.Exec("INSERT INTO operations VALUES(?,?,?,?,?,?)", id, s.Organization, kind, hash, string(result), Stamp())
		return err
	})
	return result, err
}

func Audit(t *Tx, account, actor, action string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = t.Exec("INSERT INTO audit_log(at,account_id,actor,action,detail_json) VALUES(?,?,?,?,?)", Stamp(), account, actor, action, string(b))
	return err
}

func (s *Store) Recover(ctx context.Context) error {
	return s.Write(ctx, func(t *Tx) error {
		// A queued request approved with a ceiling cannot be sent without it.
		// Keep the original payload, hash and accounting columns for lookup.
		if _, err := t.Exec(`UPDATE calls SET state='failed',accepted=0,reason_code='unsupported_parameter',
			finished_at=?,revision=revision+1 WHERE state='queued' AND budget_limit<>''
			AND submitted_at IS NULL AND accepted IS NULL AND provider_job_id=''`, Stamp()); err != nil {
			return err
		}
		_, err := t.Exec("UPDATE calls SET state='acceptance_unknown',accepted=NULL,reason_code='restart_during_submit',revision=revision+1 WHERE state='submitting'")
		return err
	})
}
func (s *Store) CleanPrompts(ctx context.Context, now time.Time) error {
	_ = ctx
	_ = now
	return nil
}
func Quota(t *Tx, digest, capability string, max int) error {
	if max < 1 {
		return &Conflict{"capability_not_supported"}
	}
	if _, err := t.Exec("INSERT INTO validation_quota VALUES(?,?,0,?) ON CONFLICT DO NOTHING", digest, capability, max); err != nil {
		return err
	}
	r, err := t.Exec("UPDATE validation_quota SET used=used+1 WHERE config_digest=? AND capability_id=? AND max_calls=? AND used<max_calls", digest, capability, max)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return &Conflict{"capability_not_supported"}
	}
	return nil
}
