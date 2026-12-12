package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceIntarrayGINControls(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"ia_gin_family_owner"})
	fixture.SchemaReferenceCleanup(t, "ia_gin_moved", "ia_gin_reuse")
	intarrayGINScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		intarrayGINMovedControl(t, p, b, c)
		intarrayGINReusedControl(t, p, b, c)
	})
}

func intarrayGINMovedControl(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := intarrayGINRun(t, p, b, c)
	const table, index = "public.ia_gin_control", "public.ia_gin_control_i"
	const indexDDL = "CREATE INDEX ia_gin_control_i ON " + table + " USING gin (a "
	const optionsDDL = " WITH (fastupdate=off, gin_pending_list_limit='64')"
	run(fixture.Exec("CREATE EXTENSION intarray SCHEMA public VERSION '1.5'", 0))
	run(fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,a integer[])", 0))
	run(fixture.Exec("INSERT INTO "+table+" VALUES(1,'{1,2,2}'),(2,'{}'),(3,NULL),(4,'{1}'),(6,'{2,3}')", 5))
	run(fixture.Exec(indexDDL+"public.gin__int_ops)"+optionsDDL, 0))
	checkCatalog := func(run func(fixture.Step), schema, classSQL string) {
		run(fixture.Prepared(intarrayGINClass(index, table, schema)))
		run(fixture.Select(`SELECT pg_get_indexdef(oid) AS ddl,reloptions::text AS options FROM pg_class WHERE oid=$1::regclass`,
			[]string{"ddl", "options"}, []string{"TEXT", "TEXT"},
			[][]any{{indexDDL + classSQL + ")" + optionsDDL, "{fastupdate=off,gin_pending_list_limit=64}"}}, index))
	}
	checkCatalog(run, "public", "gin__int_ops")
	const base = "SELECT id FROM " + table + " WHERE a "
	const publicNot = base + "OPERATOR(public.@@) $1::public.query_int ORDER BY id"
	run(intarrayGINIDs(b, publicNot, []int64{2, 4}, "!2"))
	run(fixture.Exec("CREATE SCHEMA ia_gin_moved", 0))
	run(fixture.Exec("ALTER EXTENSION intarray SET SCHEMA ia_gin_moved", 0))
	checkCatalog(run, "ia_gin_moved", "ia_gin_moved.gin__int_ops")
	const movedNot = base + "OPERATOR(ia_gin_moved.@@) $1::ia_gin_moved.query_int ORDER BY id"
	held := intarrayGINHold(t, p, c, movedNot)
	defer held.Statement.Close()
	hold := intarrayGINRun(t, p, b, held)
	hold(intarrayGINIDs(b, movedNot, []int64{2, 4}, "!2"))
	// Moving the query formal alone changes no GIN value keys or class identity.
	run(fixture.Exec("ALTER TYPE ia_gin_moved.query_int RENAME TO ia_gin_renamed_query", 0))
	checkCatalog(run, "ia_gin_moved", "ia_gin_moved.gin__int_ops")
	run(fixture.Exec("INSERT INTO "+table+" VALUES(9,'{9,9}')", 1))
	renamedNot := strings.Replace(movedNot, ".query_int", ".ia_gin_renamed_query", 1)
	renamedWant := intarrayGINIDs(b, renamedNot, []int64{2, 4, 9}, "!2")
	run(renamedWant)
	run(fixture.Prepared(renamedWant))
	run(fixture.Exec("DELETE FROM "+table+" WHERE id=9", 1))
	run(fixture.Exec("ALTER TYPE ia_gin_moved.ia_gin_renamed_query RENAME TO query_int", 0))
	hold(intarrayGINIDs(b, movedNot, []int64{2, 4}, "!2"))
	run(fixture.Exec("UPDATE "+table+" SET a='{2}' WHERE id=4", 1))
	run(fixture.Exec("INSERT INTO "+table+" VALUES(5,'{1,1}')", 1))
	run(fixture.Exec("DELETE FROM "+table+" WHERE id=6", 1))
	ordered := intarrayGINArrays(b, "SELECT id,a FROM "+table+" ORDER BY id", [][]any{
		{int64(1), "{1,2,2}"}, {int64(2), "{}"}, {int64(3), nil}, {int64(4), "{2}"}, {int64(5), "{1,1}"},
	})
	want := intarrayGINIDs(b, movedNot, []int64{2, 5}, "!2")
	typedNull := intarrayGINIDs(b, movedNot, nil, nil)
	extensionOwner := "postgres"
	if b.PG {
		extensionOwner = "stuntgres"
	}
	check := func(run func(fixture.Step)) {
		checkCatalog(run, "ia_gin_moved", "ia_gin_moved.gin__int_ops")
		intarrayGINFamily(run, "ia_gin_moved", extensionOwner, intarrayGINOwnedFamily)
		run(ordered)
		run(want)
		run(fixture.Prepared(typedNull))
	}
	insert := func(run func(fixture.Step)) {
		run(fixture.Prepared(fixture.Exec("INSERT INTO "+table+" VALUES(7,$1::integer[])", 1, "{7,7}")))
		run(intarrayGINIDs(b, movedNot, []int64{2, 5, 7}, "!2"))
	}
	remove := func(run func(fixture.Step)) {
		run(fixture.Exec("DELETE FROM "+table+" WHERE id=7", 1))
		run(want)
	}
	check(run)
	hold(want)
	hold(typedNull)
	if !b.PG {
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		old, err := b.DB.QueryContext(p.Ctx, ordered.Query)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		ordered.CheckMetadata(t, old)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		run(fixture.Select("SELECT extname FROM pg_extension WHERE extname='intarray'", []string{"extname"}, []string{"NAME"}, nil))
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		check(run)
		// Replacement restores the declaration, not the old custom parameter
		// generation. The retired plan must fail while a fresh held plan works.
		stale := fixture.ControlsReferenceDiagnostic("0A000", "cached plan must not change parameter type")
		hold(intarrayGINQueryError(movedNot, stale, "!2"))
		restored := intarrayGINHold(t, p, c, movedNot)
		defer restored.Statement.Close()
		hold = intarrayGINRun(t, p, b, restored)
		hold(want)
		hold(typedNull)
		insert(run)
		fixture.DeleteReferenceConsume(t, false, old, nil, ordered)

		// This public fixture owns a different Driver, not just a second pool
		// on the source engine. Verify destination up-to-date catalog links.
		target := fixture.NewFixture(t, false, true)
		other := target.Backends()[0]
		if err := stuntgres.Restore(p.Ctx, target.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		otherRun := intarrayGINRun(t, p, other, other.DB)
		check(otherRun)
		remove(run)
		insert(otherRun)
		check(run)
		remove(otherRun)

		before := fixture.ExtensionDump(t, p.Ctx, p.Native)
		ctx, cancel := context.WithCancel(p.Ctx)
		cancel()
		err = stuntgres.Restore(ctx, p.Native, strings.NewReader(dump))
		var state interface{ SQLState() string }
		if !errors.Is(err, context.Canceled) || errors.As(err, &state) {
			t.Fatalf("canceled Restore: %v", err)
		}
		check(run)
		bad := dump + "\nALTER INDEX " + index + " SET (gin_pending_list_limit=63);\n"
		d := intarrayGINPendingLimit()
		fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad)), &d)
		check(run)
		hold(want)
		if after := fixture.ExtensionDump(t, p.Ctx, p.Native); after != before {
			t.Fatal("failed Restore changed the committed database")
		}
	} else {
		// PostgreSQL has no native staged Restore. Run the same malformed
		// index definition as SQL and attest the live state independently.
		run(fixture.ErrorDiagnostic("CREATE INDEX ia_gin_control_bad ON "+table+" USING gin (a ia_gin_moved.gin__int_ops) WITH (gin_pending_list_limit=63)", intarrayGINPendingLimit()))
		check(run)
	}
	insert(run)
	remove(run)
	check(run)
	run(fixture.Exec("DROP EXTENSION intarray CASCADE", 0))
	run(fixture.Exec("DROP TABLE "+table, 0))
}

func intarrayGINReusedControl(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	run := intarrayGINRun(t, p, b, c)
	for _, q := range []string{
		"CREATE SCHEMA ia_gin_reuse",
		"CREATE ROLE ia_gin_family_owner",
		"GRANT USAGE,CREATE ON SCHEMA ia_gin_reuse TO ia_gin_family_owner",
		"CREATE OPERATOR FAMILY ia_gin_reuse.gin__int_ops USING gin",
		"ALTER OPERATOR FAMILY ia_gin_reuse.gin__int_ops USING gin ADD OPERATOR 21 pg_catalog.=(integer,integer), FUNCTION 1 (integer,integer) pg_catalog.btint4cmp(integer,integer)",
		"ALTER OPERATOR FAMILY ia_gin_reuse.gin__int_ops USING gin OWNER TO ia_gin_family_owner",
	} {
		run(fixture.Exec(q, 0))
	}
	const schema, owner = "ia_gin_reuse", "ia_gin_family_owner"
	const table, index = "public.ia_gin_reuse_rows", "public.ia_gin_reuse_i"
	intarrayGINFamily(run, schema, owner, intarrayGINOrdinaryFamily)
	run(fixture.Exec("CREATE EXTENSION intarray SCHEMA ia_gin_reuse VERSION '1.5'", 0))
	run(fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,a integer[])", 0))
	run(fixture.Exec("CREATE INDEX ia_gin_reuse_i ON "+table+" USING gin (a ia_gin_reuse.gin__int_ops)", 0))
	run(fixture.Exec("INSERT INTO "+table+" VALUES(1,'{2,2}'),(2,'{}'),(3,NULL)", 3))
	want := intarrayGINIDs(b, "SELECT id FROM "+table+" WHERE a OPERATOR(ia_gin_reuse.@@) $1::ia_gin_reuse.query_int ORDER BY id", []int64{2}, "!2")
	check := func(run func(fixture.Step)) {
		intarrayGINFamily(run, schema, owner, intarrayGINReusedFamily)
		run(intarrayGINClass(index, table, schema))
		run(fixture.Prepared(want))
	}
	retire := func(run func(fixture.Step)) {
		run(fixture.Exec("DROP EXTENSION intarray CASCADE", 0))
		intarrayGINFamily(run, schema, owner, intarrayGINRetiredFamily)
		run(fixture.Select("SELECT to_regclass($1) IS NULL AS dropped", []string{"dropped"}, []string{"BOOL"}, [][]any{{true}}, index))
		run(intarrayGINArrays(b, "SELECT id,a FROM "+table+" ORDER BY id", [][]any{{int64(1), "{2,2}"}, {int64(2), "{}"}, {int64(3), nil}}))
	}
	check(run)
	if !b.PG {
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		check(run)
		target := fixture.NewFixture(t, false, true)
		other := target.Backends()[0]
		otherRun := intarrayGINRun(t, p, other, other.DB)
		otherRun(fixture.Exec("CREATE ROLE "+owner, 0))
		if err := stuntgres.Restore(p.Ctx, target.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		check(otherRun)
		retire(otherRun)
		check(run)
	}
	retire(run)
}

type intarrayGINFamilyState uint8

const (
	intarrayGINOwnedFamily intarrayGINFamilyState = iota
	intarrayGINOrdinaryFamily
	intarrayGINReusedFamily
	intarrayGINRetiredFamily
)

// Loose pre-existing members use integer/integer. Keep them separate from
// intarray's builtin equality (anyarray/anyarray) and comparator (int4[]/int4[])
// that also survive CASCADE, and from its seven extension-dependent members.
func intarrayGINFamily(run func(fixture.Step), schema, owner string, state intarrayGINFamilyState) {
	const family = " f.opfmethod=2742 AND f.opfname='gin__int_ops' AND f.opfnamespace=$1::regnamespace"
	run(fixture.Select("SELECT r.rolname FROM pg_opfamily f JOIN pg_roles r ON r.oid=f.opfowner WHERE"+family,
		[]string{"rolname"}, []string{"NAME"}, [][]any{{owner}}, schema))
	var edges int64
	if state == intarrayGINOwnedFamily {
		edges = 1
	}
	run(fixture.Select(`SELECT count(*) FROM pg_opfamily f JOIN pg_depend d ON d.classid='pg_opfamily'::regclass AND d.objid=f.oid
		JOIN pg_extension e ON d.refclassid='pg_extension'::regclass AND d.refobjid=e.oid
		WHERE d.deptype='e' AND e.extname='intarray' AND`+family,
		[]string{"count"}, []string{"INT8"}, [][]any{{edges}}, schema))
	var search, support [][]any
	switch state {
	case intarrayGINOwnedFamily, intarrayGINReusedFamily:
		search = [][]any{{int64(3), "&&", "_int4", "_int4"}, {int64(6), "=", "anyarray", "anyarray"},
			{int64(7), "@>", "_int4", "_int4"}, {int64(8), "<@", "_int4", "_int4"}, {int64(20), "@@", "_int4", "query_int"}}
		support = [][]any{{int64(1), "btint4cmp", "_int4", "_int4"}, {int64(2), "ginarrayextract", "_int4", "_int4"},
			{int64(3), "ginint4_queryextract", "_int4", "_int4"}, {int64(4), "ginint4_consistent", "_int4", "_int4"}}
	case intarrayGINRetiredFamily:
		search = [][]any{{int64(6), "=", "anyarray", "anyarray"}}
		support = [][]any{{int64(1), "btint4cmp", "_int4", "_int4"}}
	}
	if state != intarrayGINOwnedFamily {
		search = append(search, []any{int64(21), "=", "int4", "int4"})
		support = append(support, []any{int64(1), "btint4cmp", "int4", "int4"})
	}
	run(fixture.Select(`SELECT a.amopstrategy,o.oprname,l.typname AS ltype,r.typname AS rtype FROM pg_amop a
		JOIN pg_opfamily f ON f.oid=a.amopfamily JOIN pg_operator o ON o.oid=a.amopopr
		JOIN pg_type l ON l.oid=a.amoplefttype JOIN pg_type r ON r.oid=a.amoprighttype WHERE`+family+` ORDER BY a.amopstrategy`,
		[]string{"amopstrategy", "oprname", "ltype", "rtype"}, []string{"INT2", "NAME", "NAME", "NAME"}, search, schema))
	s := fixture.Select(`SELECT a.amprocnum,p.proname,l.typname AS ltype,r.typname AS rtype FROM pg_amproc a
		JOIN pg_opfamily f ON f.oid=a.amprocfamily JOIN pg_proc p ON p.oid=a.amproc
		JOIN pg_type l ON l.oid=a.amproclefttype JOIN pg_type r ON r.oid=a.amprocrighttype WHERE`+family,
		[]string{"amprocnum", "proname", "ltype", "rtype"}, []string{"INT2", "NAME", "NAME", "NAME"}, support, schema)
	s.Bag = true
	run(s)
}
