package fixture

import "testing"

func CatalogQueryInt64(t *testing.T, p *Pair, e Executor, query string, args ...any) int64 {
	t.Helper()
	rows, err := e.QueryContext(p.Ctx, query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatal("missing scalar", rows.Err())
	}
	var id int64
	if err := rows.Scan(&id); err != nil {
		t.Fatal(err)
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("scalar cardinality", rows.Err())
	}
	return id
}
