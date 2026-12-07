package server

import (
	"context"
	"github.com/ehmo/mj/internal/vfchannel/media"
	"github.com/ehmo/mj/internal/vfchannel/store"
	"os"
	"path/filepath"
	"time"
)

func (s *Service) CleanExpired(ctx context.Context, now time.Time) error {
	s.mediaMu.Lock()
	defer s.mediaMu.Unlock()
	if err := s.cleanOrphanInputs(ctx); err != nil {
		return err
	}
	if err := s.Store.CleanPrompts(ctx, now); err != nil {
		return err
	}
	return s.Store.Write(ctx, func(t *store.Tx) error {
		rows, err := t.Query("SELECT call_id,state,revision FROM calls WHERE state IN ('succeeded','failed','cancelled') AND finished_at<?", now.UTC().Add(-7*24*time.Hour).Format(time.RFC3339Nano))
		if err != nil {
			return err
		}
		type expired struct {
			id, state string
			revision  int64
		}
		var list []expired
		for rows.Next() {
			var c expired
			if err = rows.Scan(&c.id, &c.state, &c.revision); err != nil {
				rows.Close()
				return err
			}
			list = append(list, c)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, c := range list {
			dir, err := media.Dir(s.Root, c.id)
			if err != nil {
				return err
			}
			// Retryable deletion: if interrupted, the next cleanup repeats the same call.
			if err = os.RemoveAll(dir); err != nil {
				return err
			}
			if err = os.RemoveAll(filepath.Join(filepath.Dir(dir), "inputs")); err != nil {
				return err
			}
			if c.state == "succeeded" {
				result, err := t.Exec("UPDATE calls SET reason_code='output_expired',revision=revision+1 WHERE call_id=? AND revision=?", c.id, c.revision)
				if err = store.CheckCAS(result, err); err != nil {
					return err
				}
			}
		}
		_, err = t.Exec("DELETE FROM operations WHERE created_at<?", now.UTC().Add(-7*24*time.Hour).Format(time.RFC3339Nano))
		return err
	})
}

// The exclusive media lock excludes input admission and running workers. SQLite
// ownership is authoritative; never descend through a symlink/junction.
func (s *Service) cleanOrphanInputs(ctx context.Context) error {
	base := filepath.Join(s.Root, "calls")
	entries, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.Store.Write(ctx, func(t *store.Tx) error {
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			id := entry.Name()
			if _, err := media.Dir(s.Root, id); err != nil {
				continue
			}
			inputs := filepath.Join(base, id, "inputs")
			st, err := os.Lstat(inputs)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
				continue
			}
			files, err := os.ReadDir(inputs)
			if err != nil {
				return err
			}
			for _, file := range files {
				if file.IsDir() || file.Type()&os.ModeSymlink != 0 {
					continue
				}
				var n int
				if err = t.Row("SELECT count(*) FROM call_inputs WHERE call_id=? AND path=?", id, file.Name()).Scan(&n); err != nil {
					return err
				}
				if n == 0 {
					if err = os.Remove(filepath.Join(inputs, file.Name())); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}
