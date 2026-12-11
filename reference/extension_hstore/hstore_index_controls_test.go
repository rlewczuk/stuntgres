package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

var hstoreIndexStoredRows = [][]any{
	{int64(1), `"a"=>NULL, "b"=>"2"`},
	{int64(2), `"a"=>"2", "b"=>NULL`},
	{int64(3), `"a"=>"NULL"`},
	{int64(4), ""},
	{int64(5), nil},
	{int64(6), `"b"=>"2"`},
	{int64(7), `"a"=>NULL, "b"=>"2"`},
	{int64(8), `""=>""`},
}

func hstoreIndexSetup(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, table, data string, count int64, defaultGist bool) {
	t.Helper()
	hstoreIndexInstall(t, p, b, c)
	run := func(s fixture.Step) { hstoreRun(t, p, b, c, s) }
	run(fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,h hstore)", 0))
	run(fixture.Exec("INSERT INTO "+table+" VALUES "+data, count))
	for _, ddl := range []string{
		"CREATE INDEX " + table + "_btree ON " + table + "(h)",
		"CREATE INDEX " + table + "_gin ON " + table + " USING gin(h)",
		"CREATE INDEX " + table + "_gist32 ON " + table + " USING gist(h " + hstoreIndexSchema + ".gist_hstore_ops(siglen=32))",
		"CREATE INDEX " + table + "_hash ON " + table + " USING hash(h)",
	} {
		run(fixture.Exec(ddl, 0))
	}
	if defaultGist {
		run(fixture.Exec("CREATE INDEX "+table+"_gist_default ON "+table+" USING gist(h)", 0))
	}
}

func hstoreIndexPersistentKeys(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, table string, defaultGist bool) {
	t.Helper()
	key := hstoreIndexSchema + ".ghstore"
	keys := []hstoreIndexKey{
		{table + "_btree", "btree", "", "", nil},
		{table + "_gin", "gin", "pg_catalog.text", "x", nil},
		{table + "_gist32", "gist", key, "p", "{siglen=32}"},
	}
	if defaultGist {
		keys = append(keys, hstoreIndexKey{table + "_gist_default", "gist", key, "p", nil})
	}
	keys = append(keys, hstoreIndexKey{table + "_hash", "hash", "", "", nil})
	hstoreIndexKeys(t, p, b, c, hstoreIndexSchema, keys...)
	hstoreRun(t, p, b, c, fixture.Exec("SET search_path=public", 0))
	for _, k := range keys {
		body := "h"
		if k.option != nil {
			body += " " + hstoreIndexSchema + ".gist_hstore_ops (siglen='32')"
		}
		hstoreIndexDefinition(t, p, b, c, k.name, "h", "CREATE INDEX "+k.name+" ON public."+table+" USING "+k.method+" ("+body+")")
	}
	hstoreIndexPath(t, p, b, c)
}

func hstoreIndexDataStep(b fixture.Backend, table string, rows [][]any) fixture.Step {
	return hstoreSelect(b, "SELECT id,h AS v FROM "+table+" ORDER BY id", []string{"id", "v"}, rows, []bool{false, true})
}

func hstoreIndexRetain(t *testing.T, p *fixture.Pair, db *sql.DB, table string) (*sql.Rows, []*sql.ColumnType) {
	t.Helper()
	// No extension-dependent SQL spelling is needed on the reader's pooled
	// session. The projected value still carries the installed hstore type.
	rows, err := db.QueryContext(p.Ctx, "SELECT id,h AS v FROM public."+table+" ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rows.Close() })
	columns, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	hstoreColumns(t, false, columns, []string{"id", "v"}, []bool{false, true})
	if columns[0].DatabaseTypeName() != "INT4" || columns[0].ScanType() != reflect.TypeFor[int64]() {
		t.Fatalf("retained id metadata %s/%v", columns[0].DatabaseTypeName(), columns[0].ScanType())
	}
	return rows, columns
}

func hstoreIndexDump(t *testing.T, p *fixture.Pair) []byte {
	t.Helper()
	dump := hstoreDump(t, p, p.Native)
	script := string(dump)
	_, _, owner := fixture.CatalogExtensionOwnerDirective(t, script, "hstore", true)
	hstoreOwnerInventory(t, owner)
	if !strings.Contains(script, `"hs_index_provider"."gist_hstore_ops" (siglen='32')`) {
		t.Fatalf("qualified key option missing from actual Dump:\n%s", script)
	}
	for _, unowned := range []string{"CREATE TYPE ", "CREATE FUNCTION ", "CREATE OPERATOR CLASS ", "CREATE OPERATOR FAMILY "} {
		if strings.Contains(script, unowned) {
			t.Fatalf("Dump re-declared installed hstore member: %s", unowned)
		}
	}
	return dump
}

// PG can execute the actual SQL bytes, but cannot supply native replacement,
// allocator, owner-marker or cancellation controls. Only mirror the SQL phase.
func hstoreIndexPostgresReplay(t *testing.T, p *fixture.Pair, dump []byte, check func(*testing.T, fixture.Backend, *sql.Conn)) {
	t.Helper()
	if p.Postgres == nil {
		return
	}
	t.Run("postgres_emitted_replay", func(t *testing.T) {
		c, err := p.Postgres.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		clean := "DROP SCHEMA IF EXISTS " + hstoreIndexSchema + " CASCADE; DROP SCHEMA public CASCADE; CREATE SCHEMA public"
		if _, err := c.ExecContext(p.Ctx, clean); err != nil {
			t.Fatal(err)
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := c.ExecContext(ctx, clean); err != nil {
				t.Error(err)
			}
		}()
		if _, err := c.ExecContext(p.Ctx, string(dump)); err != nil {
			t.Fatalf("PostgreSQL rejected actual hstore index Dump SQL: %v", err)
		}
		b := fixture.Backend{DB: p.Postgres, Recorder: p.PostgresRecord, PG: true}
		hstoreIndexPath(t, p, b, c)
		check(t, b, c)
	})
}

func hstoreIndexResetRestore(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, table string, dump []byte) {
	t.Helper()
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal(err)
	}
	hstoreRun(t, p, b, c, fixture.Select("SELECT relname FROM pg_class WHERE relname="+hstoreLiteral(table)+" AND relnamespace='public'::regnamespace::oid", []string{"relname"}, []string{"NAME"}, nil))
	if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
}

const hstoreIndexControlTable = "hs_idx_control"

func hstoreIndexControlCheck(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	hstoreIndexGraph(t, p, b, c, hstoreIndexSchema)
	hstoreIndexPersistentKeys(t, p, b, c, hstoreIndexControlTable, true)
	hstoreIndexBoth(t, p, b, c, hstoreIndexDataStep(b, hstoreIndexControlTable, hstoreIndexStoredRows))
	for _, s := range []fixture.Step{
		hstoreIndexWhere(hstoreIndexControlTable, `h @> 'a=>NULL,b=>2'`, 1, 7),
		hstoreIndexWhere(hstoreIndexControlTable, `h ? 'a'`, 1, 2, 3, 7),
		hstoreIndexWhere(hstoreIndexControlTable, `h = 'b=>2,a=>NULL'`, 1, 7),
	} {
		hstoreIndexBoth(t, p, b, c, s)
	}
}

func hstoreIndexControlDML(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	const table = hstoreIndexControlTable
	for _, s := range []fixture.Step{
		fixture.Exec("INSERT INTO "+table+" VALUES (9,'a=>NULL,b=>2')", 1),
		fixture.Prepared(fixture.Exec("UPDATE "+table+" SET h=$1::text::hstore WHERE id=1", 1, hstoreIndexCrossed)),
		fixture.Exec("DELETE FROM "+table+" WHERE id=7", 1),
	} {
		hstoreRun(t, p, b, c, s)
	}
	for _, s := range []fixture.Step{
		hstoreIndexWhere(table, `h @> 'a=>NULL,b=>2'`, 9),
		hstoreIndexWhere(table, `h ? 'a'`, 1, 2, 3, 9),
		hstoreIndexWhere(table, `h = 'b=>2,a=>NULL'`, 9),
		hstoreIndexWhere(table, "id>0", 1, 2, 3, 4, 5, 6, 8, 9),
	} {
		hstoreIndexBoth(t, p, b, c, s)
	}
}

func hstoreIndexTypeIDs(t *testing.T, p *fixture.Pair, c *sql.Conn) [2]int64 {
	t.Helper()
	var ids [2]int64
	q := "SELECT " + hstoreLiteral(hstoreIndexSchema+".hstore") + "::regtype::oid::bigint," + hstoreLiteral(hstoreIndexSchema+".ghstore") + "::regtype::oid::bigint"
	if err := c.QueryRowContext(p.Ctx, q).Scan(&ids[0], &ids[1]); err != nil || ids[0] <= 0 || ids[1] <= 0 || ids[0] == ids[1] {
		t.Fatalf("installed hstore key type identities: %v/%v", ids, err)
	}
	return ids
}

func hstoreIndexFreshControl(t *testing.T, dump []byte, sourceIDs [2]int64) {
	t.Helper()
	target := fixture.NewFixture(t, false, true)
	c, err := target.Memory.Conn(target.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	b := fixture.Backend{DB: target.Memory, Recorder: target.MemoryRecord}
	for i := range 24 {
		table := "hs_idx_occupied_" + strconv.Itoa(i)
		hstoreRun(t, target, b, c, fixture.Exec("CREATE TEMP TABLE "+table+"(n integer)", 0))
	}
	hstoreRun(t, target, b, c, fixture.Exec("INSERT INTO hs_idx_occupied_0 VALUES (73)", 1))
	hstoreInstall(t, target, b, c)
	settings := hstoreComparisonSettings(t, target, c)
	if err := stuntgres.Restore(target.Ctx, target.Native, bytes.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	if after := hstoreComparisonSettings(t, target, c); settings != after {
		t.Fatalf("fresh Restore changed caller settings %v -> %v", settings, after)
	}
	hstoreIndexPath(t, target, b, c)
	freshIDs := hstoreIndexTypeIDs(t, target, c)
	if sourceIDs[0] == freshIDs[0] || sourceIDs[1] == freshIDs[1] {
		t.Fatalf("fresh fixture did not displace both installed identities: source=%v destination=%v", sourceIDs, freshIDs)
	}
	hstoreIndexControlCheck(t, target, b, c)
	hstoreIndexBoth(t, target, b, c, fixture.Select("SELECT n FROM hs_idx_occupied_0", []string{"n"}, []string{"INT4"}, [][]any{{int64(73)}}))

	before := hstoreIndexDump(t, target)
	old, columns := hstoreIndexRetain(t, target, target.Memory, hstoreIndexControlTable)
	settings = hstoreComparisonSettings(t, target, c)
	q := "SELECT id FROM " + hstoreIndexControlTable + " WHERE h @> $1::text::hstore ORDER BY id"
	held := hstoreIndexHeld(t, target, c, q)
	for _, rejection := range []string{"owner", "late_option", "canceled"} {
		t.Run(rejection, func(t *testing.T) {
			switch rejection {
			case "owner":
				bad := hstoreInvalidOwnerDump(t, before, "gist_class_signature")
				err := stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(bad))
				var state interface{ SQLState() string }
				if err == nil || !strings.Contains(err.Error(), "invalid extension owner metadata") || errors.As(err, &state) {
					t.Fatalf("corrupted class signature must return ordinary owner error: %v", err)
				}
			case "late_option":
				bad := string(before) + "\nCREATE INDEX hs_idx_restore_bad ON public." + hstoreIndexControlTable + " USING gist(h " + hstoreIndexSchema + ".gist_hstore_ops(siglen=0));\n"
				want := fixture.ControlsReferenceDiagnostic("22023", `value 0 out of bounds for option "siglen"`)
				want.Detail = hstoreIndexSiglenRange
				fixture.AssertDiagnostic(t, stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(bad)), &want)
			case "canceled":
				ctx, cancel := context.WithCancel(target.Ctx)
				cancel()
				if err := stuntgres.Restore(ctx, target.Native, bytes.NewReader(before)); !errors.Is(err, context.Canceled) {
					t.Fatalf("pre-canceled Restore: %v", err)
				}
			}
			if identities := hstoreIndexTypeIDs(t, target, c); identities != freshIDs {
				t.Fatalf("rejected replacement changed type identities %v -> %v", freshIDs, identities)
			}
			if after := hstoreComparisonSettings(t, target, c); settings != after {
				t.Fatalf("rejected Restore changed caller settings %v -> %v", settings, after)
			}
			hstoreRun(t, target, b, held, hstoreIndexIDs(q, []int64{1, 7}, hstoreIndexMatch))
			hstoreRun(t, target, b, c, fixture.Select("SELECT relname FROM pg_class WHERE relname='hs_idx_restore_bad'", []string{"relname"}, []string{"NAME"}, nil))
			if after := hstoreIndexDump(t, target); !bytes.Equal(before, after) {
				t.Fatalf("rejected Restore changed Dump:\nbefore=%s\nafter=%s", before, after)
			}
		})
	}
	hstoreIndexControlCheck(t, target, b, c)
	hstoreIndexControlDML(t, target, b, c)
	hstoreConsume(t, old, columns, hstoreIndexStoredRows)
}

func TestReferenceHstoreIndexControls(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, hstoreIndexSchema)
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		const table = hstoreIndexControlTable
		hstoreIndexSetup(t, p, b, c, table, hstoreIndexAllEight, 8, true)
		hstoreIndexControlCheck(t, p, b, c)
		if !b.PG {
			q := "SELECT id FROM " + table + " WHERE h @> $1::text::hstore ORDER BY id"
			held := hstoreIndexHeld(t, p, c, q)
			matched := hstoreIndexIDs(q, []int64{1, 7}, hstoreIndexMatch)
			hstoreRun(t, p, b, held, matched)
			old, columns := hstoreIndexRetain(t, p, b.DB, table)
			ids := hstoreIndexTypeIDs(t, p, c)
			dump := hstoreIndexDump(t, p)
			settings := hstoreComparisonSettings(t, p, c)
			hstoreIndexResetRestore(t, p, b, c, table, dump)
			if after := hstoreComparisonSettings(t, p, c); settings != after {
				t.Fatalf("same-target Restore changed caller settings %v -> %v", settings, after)
			}
			hstoreIndexControlCheck(t, p, b, c)
			hstoreRun(t, p, b, held, matched)
			if after := hstoreIndexDump(t, p); !bytes.Equal(dump, after) {
				t.Fatalf("same-target round trip changed Dump:\nbefore=%s\nafter=%s", dump, after)
			}
			hstoreIndexFreshControl(t, dump, ids)
			hstoreIndexPostgresReplay(t, p, dump, func(t *testing.T, pg fixture.Backend, conn *sql.Conn) {
				hstoreIndexControlCheck(t, p, pg, conn)
				hstoreIndexControlDML(t, p, pg, conn)
			})
			hstoreConsume(t, old, columns, hstoreIndexStoredRows)
		}
		hstoreIndexControlDML(t, p, b, c)
	})
}
