package core_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func bufferUnitOccupiedCursor(t *testing.T, e *core.Engine, s *session.Session) (expr.SourceCursor, error) {
	t.Helper()
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Finish(nil)
	scope.Owner.Mu.Lock()
	core.ScopeAttachTransactionLocked(scope)
	scope.Owner.Mu.Unlock()
	core.SetScopeWorked(scope, true)
	view := e.CatalogRead()
	relation := view.MustRelation(enginetest.CatalogRef(t, e, view, "pg_buffercache").Address)
	shape, ok := view.LookupType(relation.RowType)
	if !ok {
		t.Fatal("ordinary view lost rowtype")
	}
	return scope.WriteHost().Contrib().PgBuffercacheOccupied(shape)
}

func TestPgBuffercacheOccupiedCursor(t *testing.T) {
	e := bufferUnitEngine(t)
	s := enginetest.StartSession(t, e, nil)

	// Empty cache yields 0 rows in occupied-only mode.
	cursor, err := bufferUnitOccupiedCursor(t, e, s)
	if err != nil {
		t.Fatal(err)
	}
	defer cursor.Close()
	if row, present, err := cursor.Next(context.Background()); err != nil || present {
		t.Fatalf("empty occupied cursor returned present=%v row=%v err=%v", present, row, err)
	}

	// Populate buffers via table creation, insert, and scan.
	enginetest.Run(t, e, "CREATE TABLE bc_occ_t (id int, pad text)")
	enginetest.Run(t, e, "INSERT INTO bc_occ_t SELECT g, repeat('x', 200) FROM generate_series(1, 200) g")
	enginetest.Run(t, e, "SELECT count(*) FROM bc_occ_t")

	// Collect occupied rows from full cursor as ground truth.
	full := bufferUnitCursor(t, e, s)
	defer full.Close()
	var wantIDs []int64
	var wantNodes []uint32
	for {
		row, present, err := full.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !present {
			break
		}
		if row.CompositeField(1).IsNull() {
			continue
		}
		id, err := row.CompositeField(0).Integer()
		if err != nil {
			t.Fatal(err)
		}
		node, err := row.CompositeField(1).OID()
		if err != nil {
			t.Fatal(err)
		}
		wantIDs = append(wantIDs, id)
		wantNodes = append(wantNodes, node)
	}
	if len(wantIDs) == 0 {
		t.Fatal("expected at least one occupied buffer after table scan")
	}

	// Occupied-only cursor must emit the exact same rows in ascending bufferid order.
	occ, err := bufferUnitOccupiedCursor(t, e, s)
	if err != nil {
		t.Fatal(err)
	}
	defer occ.Close()
	var gotIDs []int64
	var gotNodes []uint32
	for {
		row, present, err := occ.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !present {
			break
		}
		id, err := row.CompositeField(0).Integer()
		if err != nil {
			t.Fatal(err)
		}
		if row.CompositeField(1).IsNull() {
			t.Fatalf("occupied cursor emitted unoccupied bufferid=%d", id)
		}
		node, err := row.CompositeField(1).OID()
		if err != nil {
			t.Fatal(err)
		}
		if len(gotIDs) > 0 && id <= gotIDs[len(gotIDs)-1] {
			t.Fatalf("occupied cursor out of ascending order: %d after %d", id, gotIDs[len(gotIDs)-1])
		}
		gotIDs = append(gotIDs, id)
		gotNodes = append(gotNodes, node)
	}
	if len(gotIDs) != len(wantIDs) {
		t.Fatalf("occupied count = %d, want %d", len(gotIDs), len(wantIDs))
	}
	for i := range wantIDs {
		if gotIDs[i] != wantIDs[i] || gotNodes[i] != wantNodes[i] {
			t.Fatalf("row %d: got (id=%d, node=%d), want (id=%d, node=%d)", i, gotIDs[i], gotNodes[i], wantIDs[i], wantNodes[i])
		}
	}

	// Unregistered owner must still be rejected.
	cluster := e.Cluster
	e.Mu.Lock()
	dbName := e.Catalog.Current().MustDatabase(e.Catalog.DatabaseAddress()).Name()
	delete(cluster.Targets, dbName)
	e.Mu.Unlock()
	defer func() {
		e.Mu.Lock()
		cluster.Targets[dbName] = e
		e.Mu.Unlock()
	}()
	if _, err := bufferUnitOccupiedCursor(t, e, s); err == nil || !strings.Contains(err.Error(), "registered database runtime") {
		t.Fatalf("unregistered owner error = %v, want registered database runtime", err)
	}
}

func execBuffercacheQuery(t *testing.T, e *core.Engine, s *session.Session, query string, params ...sqltype.Value) ([][]sqltype.Value, error) {
	t.Helper()
	op, err := s.Acquire(context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	var importer core.FrameImporter
	if len(params) > 0 {
		importer = func(_ context.Context, _ analyze.ParameterInfo, dst []sqltype.Value, _ sqltype.InputEnvironment) error {
			copy(dst, params)
			return nil
		}
	}
	res, err := e.Execute(op, enginetest.Statement(t, query), len(params), importer)
	if err != nil {
		return nil, err
	}
	if res.Rows == nil {
		return nil, nil
	}
	defer res.Rows.Close()
	width := len(res.Rows.Schema())
	var out [][]sqltype.Value
	for {
		row := make([]sqltype.Value, width)
		ok, err := res.Rows.Next(context.Background(), row)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		out = append(out, row)
	}
	return out, nil
}

func execSingleInt64(t *testing.T, e *core.Engine, s *session.Session, query string, params ...sqltype.Value) int64 {
	t.Helper()
	rows, err := execBuffercacheQuery(t, e, s, query, params...)
	if err != nil {
		t.Fatalf("query %q failed: %v", query, err)
	}
	if len(rows) != 1 || len(rows[0]) != 1 {
		t.Fatalf("query %q returned %d rows, want 1", query, len(rows))
	}
	v, err := rows[0][0].Integer()
	if err != nil {
		t.Fatalf("query %q integer conversion: %v", query, err)
	}
	return v
}

func TestPgBuffercacheScanAllocationsAndSemantics(t *testing.T) {
	e := bufferUnitEngine(t)
	s := enginetest.StartSession(t, e, nil)

	// Error predicate on empty cache must still fail on unoccupied row 1 (not skip it).
	if _, err := execBuffercacheQuery(t, e, s, "SELECT * FROM pg_buffercache WHERE relfilenode IS NOT NULL AND 1/0 = 1"); err == nil {
		t.Fatal("expected division by zero error on empty cache")
	} else {
		var sqlErr *sqlstate.Error
		if !errors.As(err, &sqlErr) || sqlErr.Code != "22012" {
			t.Fatalf("got error %v, want SQLSTATE 22012", err)
		}
	}

	enginetest.Run(t, e, "CREATE TABLE bc_scan_t (k int)")
	enginetest.Run(t, e, "INSERT INTO bc_scan_t VALUES (1), (2)")
	enginetest.Run(t, e, "SELECT k FROM bc_scan_t")

	capacity := execSingleInt64(t, e, s, "SELECT setting::bigint FROM pg_settings WHERE name = 'shared_buffers'")
	if capacity < 1000 {
		t.Fatalf("unexpectedly small shared_buffers = %d", capacity)
	}
	total := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache")
	if total != capacity {
		t.Fatalf("unfiltered count = %d, want %d", total, capacity)
	}
	occupied := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache WHERE relfilenode IS NOT NULL")
	if occupied < 1 || occupied >= capacity {
		t.Fatalf("occupied = %d, want 1 <= occupied < %d", occupied, capacity)
	}
	unused := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache WHERE relfilenode IS NULL")
	if occupied+unused != capacity {
		t.Fatalf("occupied(%d) + unused(%d) != capacity(%d)", occupied, unused, capacity)
	}

	// Fetch target relation's OID triple.
	node := bufferUnitNode(t, e, "bc_scan_t")
	oidType, ok := e.CatalogRead().LookupType(sqltype.Oid)
	if !ok {
		t.Fatal("missing oid type")
	}
	nodeVal, err := sqltype.OIDValue(oidType, uint32(node))
	if err != nil {
		t.Fatal(err)
	}
	spaceVal, err := sqltype.OIDValue(oidType, 1663)
	if err != nil {
		t.Fatal(err)
	}
	dbOID := execSingleInt64(t, e, s, "SELECT oid::bigint FROM pg_database WHERE datname = current_database()")
	dbVal, err := sqltype.OIDValue(oidType, uint32(dbOID))
	if err != nil {
		t.Fatal(err)
	}

	targetQuery := "SELECT * FROM pg_buffercache WHERE relfilenode=$1::oid AND reltablespace=$2::oid AND reldatabase=$3::oid"
	targetParams := []sqltype.Value{nodeVal, spaceVal, dbVal}
	targetRows, err := execBuffercacheQuery(t, e, s, targetQuery, targetParams...)
	if err != nil {
		t.Fatal(err)
	}
	if len(targetRows) == 0 {
		t.Fatal("target query returned 0 rows")
	}

	// Verify filtered and LIMIT 1 queries do NOT materialize all shared_buffers slots.
	// A full 16,384-slot scan allocates > 30,000 objects; occupied-only/LIMIT 1 must be far below capacity.
	checkLowAllocs := func(name, q string, params []sqltype.Value) {
		t.Helper()
		allocs := testing.AllocsPerRun(5, func() {
			if _, err := execBuffercacheQuery(t, e, s, q, params...); err != nil {
				t.Fatal(err)
			}
		})
		if allocs >= float64(capacity) {
			t.Fatalf("%s allocated %.0f objects (shared_buffers=%d); expected O(occupied), not O(shared_buffers)", name, allocs, capacity)
		}
	}
	checkLowAllocs("target_view_filter", targetQuery, targetParams)
	checkLowAllocs("is_not_null_view", "SELECT * FROM pg_buffercache WHERE relfilenode IS NOT NULL", nil)
	checkLowAllocs("direct_srf_filter", "SELECT * FROM pg_buffercache_pages() AS p(bufferid integer, relfilenode oid, reltablespace oid, reldatabase oid, relforknumber smallint, relblocknumber bigint, isdirty boolean, usagecount smallint, pinning_backends integer) WHERE relfilenode IS NOT NULL", nil)
	checkLowAllocs("is_null_limit_1", "SELECT * FROM pg_buffercache WHERE relfilenode IS NULL LIMIT 1", nil)

	// Non-admitted predicates must still see unoccupied slots accurately.
	if got := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache WHERE relfilenode IS NULL OR relfilenode = $1::oid", nodeVal); got != unused+int64(len(targetRows)) {
		t.Fatalf("OR IS NULL count = %d, want %d", got, unused+int64(len(targetRows)))
	}
	int4Type, _ := e.CatalogRead().LookupType(sqltype.Int4)
	capVal, _ := sqltype.Integer(int4Type, capacity)
	if got := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache WHERE relfilenode = $1::oid OR bufferid = $2::int4", nodeVal, capVal); got < int64(len(targetRows))+1 {
		t.Fatalf("OR bufferid=capacity count = %d, want >= %d", got, len(targetRows)+1)
	}
	if got := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache WHERE relfilenode IS DISTINCT FROM $1::oid", nodeVal); got != capacity-int64(len(targetRows)) {
		t.Fatalf("IS DISTINCT FROM count = %d, want %d", got, capacity-int64(len(targetRows)))
	}
	if got := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache WHERE COALESCE(relfilenode, 0::oid) = 0::oid"); got != unused {
		t.Fatalf("COALESCE count = %d, want %d", got, unused)
	}
	// WITH ORDINALITY must preserve exact ordinality == bufferid.
	if got := execSingleInt64(t, e, s, "SELECT count(*) FROM ROWS FROM (pg_buffercache_pages() AS (bufferid integer, relfilenode oid, reltablespace oid, reldatabase oid, relforknumber smallint, relblocknumber bigint, isdirty boolean, usagecount smallint, pinning_backends integer)) WITH ORDINALITY AS p(bufferid, relfilenode, reltablespace, reldatabase, relforknumber, relblocknumber, isdirty, usagecount, pinning_backends, ord) WHERE relfilenode IS NOT NULL AND ord = bufferid"); got != occupied {
		t.Fatalf("WITH ORDINALITY count = %d, want %d", got, occupied)
	}
	// Self-join: filtering side A must not drop unoccupied rows from side B when side B is queried by bufferid.
	if got := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache a JOIN pg_buffercache b ON a.bufferid = b.bufferid WHERE a.relfilenode IS NOT NULL"); got != occupied {
		t.Fatalf("self-join occupied count = %d, want %d", got, occupied)
	}
	if got := execSingleInt64(t, e, s, "SELECT count(*) FROM pg_buffercache a JOIN pg_buffercache b ON a.bufferid = b.bufferid WHERE b.bufferid = $1::int4 AND b.relfilenode IS NULL", capVal); got != 1 {
		t.Fatalf("self-join unoccupied tail count = %d, want 1", got)
	}
}
