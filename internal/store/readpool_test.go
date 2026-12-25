package store

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/crowquillx/kura/internal/store/db"
)

// TestReadsBesideAWriteTransaction: with a write transaction open, a
// setting, a keyed read, a pool read and Ping answer, and with the last
// committed value; SettingForUpdate waits for the transaction. What a
// transaction committed is seen by the next read of every pool.
func TestReadsBesideAWriteTransaction(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	if err := s.SetSetting(ctx, "k", 1); err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 50; round++ {
		err := s.Tx(ctx, func(q *db.Queries) error {
			if err := q.UpsertSetting(ctx, db.UpsertSettingParams{Key: "k", Value: fmt.Sprint(round + 1), UpdatedAt: s.Now()}); err != nil {
				return err
			}
			short, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			var got int
			if _, err := s.Setting(short, "k", &got); err != nil || got != round {
				t.Fatalf("round %d: Setting beside the transaction: %d %v", round, got, err)
			}
			for name, q := range map[string]*db.Queries{"R": s.R(), "Keyed": s.Keyed()} {
				if _, err := q.CountUsers(short); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
			if err := s.Ping(short); err != nil {
				t.Fatal(err)
			}
			if round > 1 {
				return nil
			}
			wait, stop := context.WithTimeout(ctx, 50*time.Millisecond)
			defer stop()
			if _, err := s.SettingForUpdate(wait, "k", &got); err == nil {
				t.Error("SettingForUpdate did not wait for the transaction")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var a, b int
		if _, err := s.Setting(ctx, "k", &a); err != nil || a != round+1 {
			t.Fatalf("round %d: the setting reads %d after the commit (%v)", round, a, err)
		}
		if _, err := s.SettingForUpdate(ctx, "k", &b); err != nil || b != a {
			t.Fatalf("round %d: %d %v", round, b, err)
		}
	}
	for name, d := range map[string]*sql.DB{"read pool": s.r, "keyed pool": s.k} {
		if _, err := d.ExecContext(ctx, `DELETE FROM settings`); err == nil {
			t.Errorf("the %s can write", name)
		}
	}
}
