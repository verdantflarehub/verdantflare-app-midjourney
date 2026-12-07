package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/ehmo/mj/internal/vfchannel/scheduler"
	"time"
)

type Account struct {
	ID       string             `json:"account_id"`
	Label    string             `json:"label"`
	Enabled  bool               `json:"enabled"`
	Priority int                `json:"priority"`
	Proxy    string             `json:"-"`
	Policy   json.RawMessage    `json:"policy"`
	Pause    scheduler.Pause    `json:"pause"`
	Throttle scheduler.Throttle `json:"throttle"`
	Cached   json.RawMessage    `json:"cached"`
	Revision int64              `json:"revision"`
	Archived bool               `json:"archived"`
}

func NewID(prefix string) string {
	b := make([]byte, 8)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return prefix + hex.EncodeToString(b)
}
func Accounts(t *Tx) ([]Account, error) {
	rows, err := t.Query("SELECT id,label,enabled,priority,proxy_url,policy_json,pause_json,throttle_json,cached_json,revision,archived_at IS NOT NULL FROM accounts ORDER BY priority,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var a Account
		var pause, throttle, policy, cached string
		if err = rows.Scan(&a.ID, &a.Label, &a.Enabled, &a.Priority, &a.Proxy, &policy, &pause, &throttle, &cached, &a.Revision, &a.Archived); err != nil {
			return nil, err
		}
		a.Policy, a.Cached = json.RawMessage(policy), json.RawMessage(cached)
		if !json.Valid(a.Policy) || !json.Valid(a.Cached) {
			return nil, fmt.Errorf("invalid account JSON")
		}
		a.Pause, err = scheduler.ParsePause(pause)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(throttle), &a.Throttle); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func FindAccount(t *Tx, id string) (Account, error) {
	all, e := Accounts(t)
	if e != nil {
		return Account{}, e
	}
	for _, a := range all {
		if a.ID == id {
			return a, nil
		}
	}
	return Account{}, &Conflict{"ACCOUNT_NOT_FOUND"}
}
func Pending(t *Tx, id string, queued bool) (int, error) {
	var n int
	q := "SELECT count(*) FROM calls WHERE account_id=? AND state IN ('submitting','running','acceptance_unknown')"
	if queued {
		q = "SELECT count(*) FROM calls WHERE account_id=? AND state IN ('queued','submitting','running','acceptance_unknown')"
	}
	e := t.Row(q, id).Scan(&n)
	return n, e
}
func SlotQuota(t *Tx, max int) error {
	var n int
	e := t.Row(`SELECT count(*) FROM accounts a WHERE archived_at IS NULL AND (enabled=1 OR EXISTS(SELECT 1 FROM calls c WHERE c.account_id=a.id AND c.state IN ('submitting','running','acceptance_unknown')))`).Scan(&n)
	if e != nil {
		return e
	}
	if n >= max {
		return &Conflict{"SLOT_LIMIT"}
	}
	return nil
}
func CreateAccount(t *Tx, label, proxy string, enabled bool, priority, maxSlots, maxAccounts int) (Account, error) {
	var n int
	if e := t.Row("SELECT count(*) FROM accounts WHERE archived_at IS NULL").Scan(&n); e != nil {
		return Account{}, e
	}
	if n >= maxAccounts {
		return Account{}, &Conflict{"ACCOUNT_LIMIT"}
	}
	if enabled {
		if e := SlotQuota(t, maxSlots); e != nil {
			return Account{}, e
		}
	}
	id := NewID("acct_")[:13]
	_, e := t.Exec("INSERT INTO accounts(id,label,enabled,priority,proxy_url,policy_json,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)", id, label, enabled, priority, proxy, DefaultPolicy, Stamp(), Stamp())
	if e != nil {
		return Account{}, e
	}
	return FindAccount(t, id)
}
func UpdateAccount(t *Tx, id string, revision int64, label string, enabled bool, priority, maxSlots int) error {
	a, e := FindAccount(t, id)
	if e != nil {
		return e
	}
	if a.Archived {
		return &Conflict{"ACCOUNT_DISABLED"}
	}
	if revision != a.Revision {
		return &Conflict{"REVISION_CONFLICT"}
	}
	if enabled && !a.Enabled {
		pending, e := Pending(t, id, false)
		if e != nil {
			return e
		}
		if pending == 0 {
			if e = SlotQuota(t, maxSlots); e != nil {
				return e
			}
		}
	}
	r, e := t.Exec("UPDATE accounts SET label=?,enabled=?,priority=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?", label, enabled, priority, Stamp(), id, revision)
	if e = CheckCAS(r, e); e != nil {
		return e
	}
	if !enabled {
		_, e = t.Exec("UPDATE calls SET state='failed',accepted=0,reason_code='account_disabled',finished_at=?,revision=revision+1 WHERE account_id=? AND state='queued' AND account_pinned=1", Stamp(), id)
		if e != nil {
			return e
		}
		_, e = t.Exec("UPDATE prompt_vault SET expires_at=? WHERE call_id IN (SELECT call_id FROM calls WHERE account_id=? AND reason_code='account_disabled' AND state='failed')", time.Now().UTC().Add(24*time.Hour).Format(time.RFC3339Nano), id)
	}
	return e
}
func SavePause(t *Tx, a Account) error {
	p, e := json.Marshal(a.Pause)
	if e != nil {
		return e
	}
	th, e := json.Marshal(a.Throttle)
	if e != nil {
		return e
	}
	r, e := t.Exec("UPDATE accounts SET pause_json=?,throttle_json=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?", string(p), string(th), Stamp(), a.ID, a.Revision)
	return CheckCAS(r, e)
}
func (s *Store) PauseEvent(ctx context.Context, id, reason string, hold, clear bool) error {
	return s.Write(ctx, func(t *Tx) error {
		a, e := FindAccount(t, id)
		if e != nil {
			return e
		}
		if clear {
			a.Pause.Clear(reason, hold)
		} else {
			c := scheduler.Cause{Since: time.Now().UTC()}
			if hold {
				a.Pause.Holds[reason] = c
			} else {
				a.Pause.Blocks[reason] = c
			}
		}
		return SavePause(t, a)
	})
}
func Archive(t *Tx, id string, revision int64) error {
	a, e := FindAccount(t, id)
	if e != nil {
		return e
	}
	n, e := Pending(t, id, true)
	if e != nil {
		return e
	}
	if a.Enabled || n != 0 {
		return &Conflict{"ACCOUNT_BUSY"}
	}
	r, e := t.Exec("UPDATE accounts SET archived_at=?,updated_at=?,revision=revision+1 WHERE id=? AND revision=?", Stamp(), Stamp(), id, revision)
	return CheckCAS(r, e)
}
func PolicyValidate(raw json.RawMessage) error { _, err := ParsePolicy(raw); return err }
