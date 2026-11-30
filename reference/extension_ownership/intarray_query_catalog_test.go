package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

type intarrayQueryNames struct {
	schema, forward, reverse string
}

var intarrayQueryOriginal = intarrayQueryNames{"ia_provider", "boolop", "rboolop"}
var intarrayQueryMoved = intarrayQueryNames{"ia_collision", "iq_forward", "iq_reverse"}

type intarrayQueryIDs struct {
	extension, typ, forward, reverse, selectivity, match, converse int64
}

func intarrayQueryCatalog(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, names intarrayQueryNames, owner string) intarrayQueryIDs {
	t.Helper()
	run := func(s fixture.Step) { intarrayQueryBoth(t, p, b, c, s) }
	typ := names.schema + ".query_int"
	left, right := "integer[],"+typ, typ+",integer[]"
	const estimatorArgs = "internal,oid,internal,integer"
	const extension = "(SELECT oid FROM pg_extension WHERE extname='intarray')"
	resolve := fmt.Sprintf(`SELECT %s::bigint, '%s'::regtype::bigint,
		'%s.%s(%s)'::regprocedure::bigint, '%s.%s(%s)'::regprocedure::bigint,
		'%s._int_matchsel(%s)'::regprocedure::bigint,
		'%s.@@(%s)'::regoperator::bigint, '%s.~~(%s)'::regoperator::bigint`,
		extension, typ, names.schema, names.forward, left, names.schema, names.reverse, right,
		names.schema, estimatorArgs, names.schema, left, names.schema, right)
	var oid intarrayQueryIDs
	if err := c.QueryRowContext(p.Ctx, resolve).Scan(&oid.extension, &oid.typ, &oid.forward, &oid.reverse, &oid.selectivity, &oid.match, &oid.converse); err != nil {
		t.Fatal("resolve exact intarray identities", err)
	}
	seen := make(map[int64]bool, 7)
	for _, id := range []int64{oid.extension, oid.typ, oid.forward, oid.reverse, oid.selectivity, oid.match, oid.converse} {
		if id <= 0 || seen[id] {
			t.Fatalf("invalid or aliased installed identities %+v", oid)
		}
		seen[id] = true
	}

	q := fmt.Sprintf(`SELECT e.extname,e.extversion,n.nspname,r.rolname,e.extrelocatable
		FROM (SELECT * FROM pg_extension WHERE oid=%d::oid) e
		JOIN pg_namespace n ON n.oid=e.extnamespace JOIN pg_roles r ON r.oid=e.extowner`, oid.extension)
	run(fixture.Select(q, []string{"extname", "extversion", "nspname", "rolname", "extrelocatable"}, []string{"NAME", "TEXT", "NAME", "NAME", "BOOL"}, [][]any{{"intarray", "1.5", names.schema, owner, true}}))
	member := func(class, id int64) {
		q := fmt.Sprintf(`SELECT refobjid=%d::oid AS owned FROM pg_depend
			WHERE classid=%d AND objid=%d::oid AND objsubid=0 AND refclassid=3079 AND refobjsubid=0 AND deptype='e'`, oid.extension, class, id)
		run(fixture.Select(q, []string{"owned"}, []string{"BOOL"}, [][]any{{true}}))
	}
	for _, proc := range []struct {
		id                      int64
		name, src, args, result string
		vol                     string
		nargs                   int64
		comment                 bool
	}{
		{oid.forward, names.forward, "boolop", fmt.Sprintf("1007 %d", oid.typ), "16", "i", 2, true},
		{oid.reverse, names.reverse, "rboolop", fmt.Sprintf("%d 1007", oid.typ), "16", "i", 2, true},
		{oid.selectivity, "_int_matchsel", "_int_matchsel", "2281 26 2281 23", "701", "s", 4, false},
	} {
		q := fmt.Sprintf(`SELECT p.proname,p.proargtypes::text AS args,p.prorettype::text AS result,p.pronargs,
			p.prokind,p.proretset,p.proisstrict,p.provolatile,p.proparallel,l.lanname,p.prosrc,p.probin,n.nspname,r.rolname
			FROM (SELECT * FROM pg_proc WHERE oid=%d::oid) p JOIN pg_language l ON l.oid=p.prolang
			JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner`, proc.id)
		run(fixture.Select(q, []string{"proname", "args", "result", "pronargs", "prokind", "proretset", "proisstrict", "provolatile", "proparallel", "lanname", "prosrc", "probin", "nspname", "rolname"},
			[]string{"NAME", "TEXT", "TEXT", "INT2", "CHAR", "BOOL", "BOOL", "CHAR", "CHAR", "NAME", "TEXT", "TEXT", "NAME", "NAME"},
			[][]any{{proc.name, proc.args, proc.result, proc.nargs, "f", false, true, proc.vol, "s", "c", proc.src, "$libdir/_int", names.schema, owner}}))
		member(1255, proc.id)
		if proc.comment {
			q := fmt.Sprintf(`SELECT description FROM pg_description WHERE classoid=1255 AND objoid=%d::oid AND objsubid=0`, proc.id)
			run(fixture.Select(q, []string{"description"}, []string{"TEXT"}, [][]any{{"boolean operation with array"}}))
		}
	}

	for _, op := range []struct {
		name                                string
		id, left, right, backer, commutator int64
	}{
		{"@@", oid.match, 1007, oid.typ, oid.forward, oid.converse},
		{"~~", oid.converse, oid.typ, 1007, oid.reverse, oid.match},
	} {
		q := fmt.Sprintf(`SELECT o.oprname,o.oprkind,o.oprleft=%d::oid AS lhs,o.oprright=%d::oid AS rhs,o.oprresult=16::oid AS result,
			o.oprcode::oid=%d::oid AS backer,o.oprcom=%d::oid AS commutator,o.oprnegate=0::oid AS negator,
			o.oprrest::oid=%d::oid AS restrictor,o.oprjoin::oid=1303::oid AS joiner,o.oprcanhash,o.oprcanmerge,n.nspname,r.rolname
			FROM (SELECT * FROM pg_operator WHERE oid=%d::oid) o
			JOIN pg_namespace n ON n.oid=o.oprnamespace JOIN pg_roles r ON r.oid=o.oprowner`, op.left, op.right, op.backer, op.commutator, oid.selectivity, op.id)
		run(fixture.Select(q, []string{"oprname", "oprkind", "lhs", "rhs", "result", "backer", "commutator", "negator", "restrictor", "joiner", "oprcanhash", "oprcanmerge", "nspname", "rolname"},
			[]string{"NAME", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "NAME", "NAME"},
			[][]any{{op.name, "b", true, true, true, true, true, true, true, true, false, false, names.schema, owner}}))
		member(2617, op.id)

		// The reciprocal links are not hard edges. The builtin array, boolean,
		// and contjoinsel are pinned and have no ordinary dependency rows.
		q = fmt.Sprintf(`SELECT refclassid::bigint AS class,refobjid::bigint AS object FROM pg_depend
			WHERE classid=2617 AND objid=%d::oid AND objsubid=0 AND refobjsubid=0
			AND (refclassid=2617 OR (deptype='n' AND refclassid IN (1247,1255)))`, op.id)
		s := fixture.Select(q, []string{"class", "object"}, []string{"INT8", "INT8"}, [][]any{
			{int64(1247), oid.typ}, {int64(1255), op.backer}, {int64(1255), oid.selectivity},
		})
		s.Bag = true
		run(s)
	}
	return oid
}

func intarrayQueryOwner(b fixture.Backend) string {
	if b.PG {
		return "stuntgres"
	}
	return "postgres"
}

func TestReferenceIntarrayQueryCatalog(t *testing.T) {
	intarrayQueryScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		intarrayQueryCatalog(t, p, b, c, intarrayQueryOriginal, intarrayQueryOwner(b))
	})
}

func TestReferenceIntarrayQueryCommutatorRetirement(t *testing.T) {
	intarrayQueryScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		const forward = "ia_provider.@@(integer[],ia_provider.query_int)"
		const reverse = "ia_provider.~~(ia_provider.query_int,integer[])"
		var survivor, retired int64
		if err := c.QueryRowContext(p.Ctx, "SELECT '"+forward+"'::regoperator::bigint,'"+reverse+"'::regoperator::bigint").Scan(&survivor, &retired); err != nil {
			t.Fatal(err)
		}
		if survivor <= 0 || retired <= 0 || survivor == retired {
			t.Fatalf("invalid operator pair: %d and %d", survivor, retired)
		}
		for _, sql := range []string{"ALTER EXTENSION intarray DROP OPERATOR " + reverse, "DROP OPERATOR " + reverse} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(sql, 0))
		}
		q := `SELECT oprcom=0::oid AS link_cleared,
			NOT EXISTS (SELECT 1 FROM pg_operator WHERE oid=$2::oid) AS retired
			FROM pg_operator WHERE oid=$1::oid`
		intarrayQueryBoth(t, p, b, c, fixture.Select(q, []string{"link_cleared", "retired"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}, survivor, retired))
		q = "SELECT ARRAY[1,2] OPERATOR(ia_provider.@@) '1&2'::ia_provider.query_int AS matched"
		intarrayQueryBoth(t, p, b, c, fixture.Select(q, []string{"matched"}, []string{"BOOL"}, [][]any{{true}}))
	})
}
