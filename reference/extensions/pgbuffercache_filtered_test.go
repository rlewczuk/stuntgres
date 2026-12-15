package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePgBuffercacheFiltered(t *testing.T) {
	bcScenario(t, true, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		bcDDL(t, p, b, c, "CREATE TABLE bc_part.filtered_heap(k integer)", "ALTER TABLE bc_part.filtered_heap SET(autovacuum_enabled=false)")
		bcRun(t, p, b, c, fixture.Exec("INSERT INTO bc_part.filtered_heap VALUES(1)", 1))
		bcReadHeap(t, p, b, c, "SELECT k FROM bc_part.filtered_heap")

		node, space, database := bcStorage(t, p, c, "bc_part.filtered_heap")
		capacity := bcCapacity(t, p, c)

		var total int64
		if err := c.QueryRowContext(p.Ctx, "SELECT count(*) FROM bc_part.pg_buffercache").Scan(&total); err != nil || total != capacity {
			t.Fatalf("unfiltered count = %d (err=%v), want %d", total, err, capacity)
		}

		// Strict occupied filter (direct and prepared).
		strictSQL := "SELECT * FROM bc_part.pg_buffercache WHERE relfilenode=$1::oid AND reltablespace=$2::oid AND reldatabase=$3::oid"
		directRows := bcQuery(t, p, b, c, strictSQL, true, node, space, database)
		if len(directRows) == 0 {
			t.Fatal("direct strict filter returned 0 rows")
		}
		stmt, err := c.PrepareContext(p.Ctx, strictSQL)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		rows, err := stmt.QueryContext(p.Ctx, node, space, database)
		if err != nil {
			t.Fatal(err)
		}
		prepRows := bcRows(t, rows, b.PG, true, bcNames, bcTypes)
		if len(prepRows) == 0 {
			t.Fatal("prepared strict filter returned 0 rows")
		}
		for _, row := range prepRows {
			if row[1] != node || row[2] != space || row[3] != database {
				t.Fatalf("prepared strict filter row mismatch: %v", row)
			}
		}

		// Strict IS NOT NULL filter and IS NULL filter.
		var occupied, unused int64
		if err := c.QueryRowContext(p.Ctx, "SELECT count(*) FROM bc_part.pg_buffercache WHERE relfilenode IS NOT NULL").Scan(&occupied); err != nil {
			t.Fatal(err)
		}
		if err := c.QueryRowContext(p.Ctx, "SELECT count(*) FROM bc_part.pg_buffercache WHERE relfilenode IS NULL").Scan(&unused); err != nil {
			t.Fatal(err)
		}
		if occupied < 1 || unused < 1 || occupied >= capacity || unused >= capacity {
			t.Fatalf("occupied=%d unused=%d capacity=%d", occupied, unused, capacity)
		}
		var snapOccupied, snapUnused int64
		if err := c.QueryRowContext(p.Ctx, "SELECT count(*) FILTER (WHERE relfilenode IS NOT NULL), count(*) FILTER (WHERE relfilenode IS NULL) FROM bc_part.pg_buffercache").Scan(&snapOccupied, &snapUnused); err != nil {
			t.Fatal(err)
		}
		if snapOccupied+snapUnused != capacity {
			t.Fatalf("snapshot occupied(%d) + unused(%d) != capacity(%d)", snapOccupied, snapUnused, capacity)
		}

		// IS NULL LIMIT 1 (direct and prepared).
		bcUnused(t, p, b, c)
		limitSQL := "SELECT * FROM bc_part.pg_buffercache WHERE relfilenode IS NULL LIMIT 1"
		limitStmt, err := c.PrepareContext(p.Ctx, limitSQL)
		if err != nil {
			t.Fatal(err)
		}
		defer limitStmt.Close()
		limitRaw, err := limitStmt.QueryContext(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		limitRows := bcRows(t, limitRaw, b.PG, true, bcNames, bcTypes)
		if len(limitRows) != 1 || limitRows[0][0] == nil || limitRows[0][1] != nil {
			t.Fatalf("prepared IS NULL LIMIT 1 = %v, want 1 unoccupied row", limitRows)
		}

		// OR predicate that can match an unoccupied row (bufferid = capacity).
		var orCount int64
		if err := c.QueryRowContext(p.Ctx, "SELECT count(*) FROM bc_part.pg_buffercache WHERE relfilenode=$1::oid OR bufferid=$2::int4", node, capacity).Scan(&orCount); err != nil {
			t.Fatal(err)
		}
		if orCount < int64(len(directRows)) {
			t.Fatalf("OR bufferid count = %d, want >= %d", orCount, len(directRows))
		}

		// IS DISTINCT FROM must include unoccupied rows.
		var distinctCount int64
		if err := c.QueryRowContext(p.Ctx, "SELECT count(*) FROM bc_part.pg_buffercache WHERE relfilenode IS DISTINCT FROM 0::oid").Scan(&distinctCount); err != nil {
			t.Fatal(err)
		}
		if distinctCount != capacity {
			t.Fatalf("IS DISTINCT FROM 0::oid count = %d, want %d", distinctCount, capacity)
		}

		// COALESCE must include unoccupied rows.
		var coalesceCount int64
		if err := c.QueryRowContext(p.Ctx, "SELECT count(*) FROM bc_part.pg_buffercache WHERE COALESCE(relfilenode, 0::oid) = 0::oid").Scan(&coalesceCount); err != nil {
			t.Fatal(err)
		}
		if coalesceCount < 1 || coalesceCount >= capacity {
			t.Fatalf("COALESCE count = %d, want 1 <= count < %d", coalesceCount, capacity)
		}

		// Erroring predicate must still raise division by zero (22012).
		bcRun(t, p, b, c, fixture.Error("SELECT count(*) FROM bc_part.pg_buffercache WHERE relfilenode IS NOT NULL AND 1/0 = 1", "22012"))
	})
}
