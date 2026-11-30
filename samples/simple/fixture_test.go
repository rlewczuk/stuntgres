package shop

import (
	"database/sql"
	_ "embed"
	"testing"

	"stuntgres"
)

//go:embed schema.sql
var schemaSQL string

// newTestStore returns a Store on its own empty database. A new driver owns a
// new in-memory database, so tests share nothing and can run in parallel.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	connector, err := stuntgres.NewDriver().OpenConnector("shop")
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { db.Close() })
	if _, err := db.ExecContext(t.Context(), schemaSQL); err != nil {
		t.Fatal(err)
	}
	return NewStore(db)
}
