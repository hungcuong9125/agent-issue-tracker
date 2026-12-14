package ait

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOpenAppliesPragmasToEveryPooledConnection(t *testing.T) {
	ctx := context.Background()
	a, err := Open(ctx, filepath.Join(t.TempDir(), "ait.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer a.Close()

	conns := make([]*sql.Conn, 4)
	for i := range conns {
		c, err := a.db.Conn(ctx)
		if err != nil {
			t.Fatalf("conn %d: %v", i, err)
		}
		defer c.Close()
		conns[i] = c
	}
	for i, c := range conns {
		var fk, busy int
		if err := c.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", i, err)
		}
		if err := c.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busy); err != nil {
			t.Fatalf("conn %d busy_timeout: %v", i, err)
		}
		if fk != 1 || busy < 5000 {
			t.Fatalf("conn %d: foreign_keys=%d busy_timeout=%d, want 1 and >=5000", i, fk, busy)
		}
	}
}
