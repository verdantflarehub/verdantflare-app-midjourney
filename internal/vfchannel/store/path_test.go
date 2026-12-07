package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDatabasePathRoundTrip(t *testing.T) {
	for _, name := range []string{"channel.db", "空 格 # percent%.db", "query?.db"} {
		if filepath.Separator == '\\' && name == "query?.db" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), name)
			db, err := Open(context.Background(), path, "org")
			if err != nil {
				t.Fatal(err)
			}
			if err = db.DB.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(path); err != nil {
				t.Fatal("database not created at requested path", err)
			}
			db, err = Open(context.Background(), path, "org")
			if err != nil {
				t.Fatal(err)
			}
			defer db.DB.Close()
		})
	}
}
