package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/store"
)

// Worker is bound to one account. Poll and download must use that same session,
// including while its account is disabled or under human control.
type Worker interface {
	Submit(context.Context, Request) (string, int, error)
	Poll(context.Context, string) (string, error)
	Download(context.Context, string) ([][]byte, error)
	VerifyJob(context.Context, string) error
}

func (s *Service) loadRequest(ctx context.Context, id string) (Request, error) {
	var r Request
	err := s.Store.Write(ctx, func(t *store.Tx) error {
		var params, prompt string
		err := t.Row(`SELECT organization_id,project_id,user_id,domain_task_id,idempotency_key,capability_id,model_id,params_json,p.prompt FROM calls c JOIN prompt_vault p USING(call_id) WHERE c.call_id=? AND organization_id=?`, id, s.Store.Organization).Scan(&r.Organization, &r.Project, &r.User, &r.Task, &r.Key, &r.Capability, &r.Model, &params, &prompt)
		if err != nil {
			return err
		}
		if err = json.Unmarshal([]byte(params), &r.Parameters); err != nil {
			return err
		}
		r.Parameters["prompt"] = prompt
		rows, err := t.Query("SELECT role,ordinal,sha256,path FROM call_inputs WHERE call_id=? ORDER BY role,ordinal", id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var in Input
			var digest, path string
			if err = rows.Scan(&in.Role, &in.Ordinal, &digest, &path); err != nil {
				return err
			}
			in.Bytes, in.MIME, err = media.ReadInput(s.Root, id, path, digest)
			if err != nil {
				return err
			}
			r.Inputs = append(r.Inputs, in)
		}
		return rows.Err()
	})
	return r, err
}

// ReassignQueued never touches pinned or previously submitted calls.
func (s *Service) ReassignQueued(ctx context.Context) error {
	return s.Store.Write(ctx, func(t *store.Tx) error {
		rows, err := t.Query("SELECT call_id FROM calls WHERE state='queued' AND account_pinned=0 ORDER BY created_at,call_id")
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, id := range ids {
			c, err := ReadCall(t, "call_id=?", id)
			if err != nil {
				return err
			}
			a, err := store.FindAccount(t, c.Account)
			if err != nil {
				return err
			}
			a.Pause.Expire(time.Now())
			if a.Enabled && !a.Archived && a.Pause.Reason() == "" && s.Ready != nil && s.Ready(a.ID) {
				continue
			}
			var raw string
			if err = t.Row("SELECT params_json FROM calls WHERE call_id=?", id).Scan(&raw); err != nil {
				return err
			}
			r := Request{}
			if err = json.Unmarshal([]byte(raw), &r.Parameters); err != nil {
				return err
			}
			target, err := s.selectAccount(t, r)
			if err != nil {
				continue
			}
			result, err := t.Exec("UPDATE calls SET account_id=?,revision=revision+1 WHERE call_id=? AND revision=? AND state='queued' AND account_pinned=0", target.ID, id, c.Revision)
			if err = store.CheckCAS(result, err); err != nil {
				return err
			}
			if err = store.Audit(t, target.ID, "system", "reassign", map[string]string{"call_id": id, "from_account_id": c.Account, "to_account_id": target.ID}); err != nil {
				return err
			}
		}
		return nil
	})
}

// StepAccount is serialized per account by the runtime. Claim also protects
// against competing submitters: only its winning transition sends a request.
func (s *Service) StepAccount(ctx context.Context, account string, w Worker) error {
	s.mediaMu.RLock()
	defer s.mediaMu.RUnlock()
	lock, _ := s.accountLocks.LoadOrStore(account, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	rows, err := s.Store.DB.QueryContext(ctx, "SELECT call_id FROM calls WHERE account_id=? AND state IN ('queued','running') ORDER BY created_at,call_id", account)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		c, err := s.Get(ctx, id, false)
		if err != nil {
			return err
		}
		if c.Account != account {
			continue
		}
		switch c.State {
		case "queued":
			req, err := s.loadRequest(ctx, id)
			if err != nil {
				return err
			}
			claimed, err := s.claimAccount(ctx, id, account, time.Now())
			if err != nil {
				continue
			}
			if claimed.Account != account {
				return fmt.Errorf("worker account mismatch")
			}
			job, status, submitErr := w.Submit(ctx, req)
			// Persist uncertainty even if shutdown cancelled the browser operation.
			save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err = s.SubmissionResult(save, id, job, status, submitErr)
			cancel()
			if err != nil {
				return err
			}
		case "running":
			restored, err := media.Recover(s.Root, c.ID, c.Job, func(m media.Manifest) error { return s.CommitOutputs(ctx, m) })
			if err != nil {
				return err
			}
			if restored {
				continue
			}
			state, err := w.Poll(ctx, c.Job)
			if err != nil {
				continue
			}
			if state == "failed" {
				if err = s.failRunning(ctx, c, "provider_failed"); err != nil {
					return err
				}
				continue
			}
			if state != "succeeded" {
				continue
			}
			images, err := w.Download(ctx, c.Job)
			if err != nil {
				continue
			}
			if err = media.Persist(s.Root, c.ID, c.Job, images, nil, func(m media.Manifest) error { return s.CommitOutputs(ctx, m) }); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *Service) failRunning(ctx context.Context, c Call, reason string) error {
	return s.Store.Write(ctx, func(t *store.Tx) error {
		result, err := t.Exec("UPDATE calls SET state='failed',reason_code=?,finished_at=?,revision=revision+1 WHERE call_id=? AND revision=? AND state='running'", reason, store.Stamp(), c.ID, c.Revision)
		if err = store.CheckCAS(result, err); err != nil {
			return err
		}
		_, err = t.Exec("UPDATE prompt_vault SET expires_at=? WHERE call_id=?", time.Now().UTC().Add(24*time.Hour).Format(time.RFC3339Nano), c.ID)
		return err
	})
}

// RestoreOutputs runs before workers start. Complete manifests finish locally;
// corrupt succeeded results become read-only retrievals of the original job.
func (s *Service) RestoreOutputs(ctx context.Context) error {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	rows, err := s.Store.DB.QueryContext(ctx, "SELECT call_id FROM calls WHERE state IN ('running','succeeded')")
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		c, err := s.Get(ctx, id, false)
		if err != nil {
			return err
		}
		if c.Reason == "output_expired" {
			continue
		}
		if c.State == "succeeded" {
			if _, err = media.ReadManifest(s.Root, id, c.Job); err == nil {
				continue
			}
			if s.CanRefetch != nil && !s.CanRefetch(ctx, c.Account, c.Job) {
				err = s.Store.Write(ctx, func(t *store.Tx) error {
					result, e := t.Exec("UPDATE calls SET reason_code='output_missing',revision=revision+1 WHERE call_id=? AND revision=?", id, c.Revision)
					if e = store.CheckCAS(result, e); e != nil {
						return e
					}
					return store.Audit(t, c.Account, "system", "output_missing", map[string]string{"call_id": id})
				})
				if err != nil {
					return err
				}
				continue
			}
			err = s.Store.Write(ctx, func(t *store.Tx) error {
				result, e := t.Exec("UPDATE calls SET state='running',reason_code='output_refetch',revision=revision+1 WHERE call_id=? AND revision=? AND state='succeeded'", id, c.Revision)
				if e = store.CheckCAS(result, e); e != nil {
					return e
				}
				if _, e = t.Exec("DELETE FROM call_outputs WHERE call_id=?", id); e != nil {
					return e
				}
				if _, e = t.Exec("UPDATE prompt_vault SET expires_at=NULL WHERE call_id=?", id); e != nil {
					return e
				}
				return store.Audit(t, c.Account, "system", "output_refetch", map[string]string{"call_id": id})
			})
			if err != nil {
				return err
			}
		}
		if _, err = media.Recover(s.Root, id, c.Job, func(m media.Manifest) error { return s.CommitOutputs(ctx, m) }); err != nil {
			return err
		}
	}
	return nil
}
