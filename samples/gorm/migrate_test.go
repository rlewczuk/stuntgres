package shop

import (
	"database/sql"
	"testing"
)

func tableCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_tables
		WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMigrateUpDownUp(t *testing.T) {
	t.Parallel()
	_, owner := newOwnerDB(t)
	ctx := t.Context()
	provider, err := newProvider(owner)
	if err != nil {
		t.Fatal(err)
	}

	if err := Migrate(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if n := tableCount(t, owner); n != 4 {
		t.Errorf("tables after up = %d, want 4", n)
	}
	if _, err := provider.DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if n := tableCount(t, owner); n != 0 {
		t.Errorf("tables after down = %d, want 0", n)
	}
	if err := Migrate(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if n := tableCount(t, owner); n != 4 {
		t.Errorf("tables after second up = %d, want 4", n)
	}
}
