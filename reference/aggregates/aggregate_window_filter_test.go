package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const windowFilterOwnedSupport = "(integer) (SFUNC=pg_catalog.int4pl,STYPE=int4,INITCOND='100',MSFUNC=pg_catalog.int4pl,MINVFUNC=pg_catalog.int4mi,MSTYPE=int4,MINITCOND='0'"

func windowFilterOwnedSetup(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	lifecycleExec(t, p, b, c,
		"CREATE TABLE wf_owned(id integer,x integer,keep boolean)",
		"CREATE AGGREGATE wf_sum"+windowFilterOwnedSupport+")")
	createAggregateRun(t, p, b, c, fixture.Exec("INSERT INTO wf_owned VALUES (1,2,true),(2,0,false),(3,5,true),(4,7,true),(5,11,NULL)", 5))
}

func TestReferenceWindowAggregateFilterOwnedMoving(t *testing.T) {
	createAggregateScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		windowFilterOwnedSetup(t, p, b, c)
		lifecycleExec(t, p, b, c,
			"CREATE SEQUENCE wf_owned_seq START 1",
			"CREATE AGGREGATE wf_forced"+windowFilterOwnedSupport+",FINALFUNC_MODIFY=read_write,MFINALFUNC_MODIFY=read_only)")

		const volatile = "CASE WHEN keep THEN nextval('wf_owned_seq')>0 ELSE keep END"
		const subplan = "(SELECT wf_owned.keep)"
		// Row 2 would divide by zero on entry or inverse removal. The seeds
		// distinguish regular replay (100) from moving transitions (0).
		moving := []any{int64(5), int64(5), int64(2), int64(3), int64(1)}
		regular := []any{int64(105), int64(105), int64(102), int64(103), int64(101)}
		for _, tc := range []struct {
			name, aggregate, predicate string
			want                       []any
		}{
			{"stable", "wf_sum", "keep", moving},
			{"volatile", "wf_sum", volatile, regular},
			{"subplan", "wf_sum", subplan, regular},
			{"forced_volatile", "wf_forced", volatile, moving},
			{"forced_subplan", "wf_forced", subplan, moving},
		} {
			t.Run(tc.name, func(t *testing.T) {
				q := "SELECT id," + tc.aggregate + "(10/x) FILTER (WHERE " + tc.predicate + ") OVER(ORDER BY id ROWS 1 PRECEDING) AS v FROM wf_owned ORDER BY id"
				createAggregateBoth(t, p, b, c, movingRows(q, tc.want...))
			})
		}
		t.Run("inverse_member_order", func(t *testing.T) {
			lifecycleExec(t, p, b, c, "CREATE SEQUENCE wf_inverse_a", "CREATE SEQUENCE wf_inverse_b")
			// Both filters advance once per member. At the third peer group,
			// two members leave; one occurrence must not advance twice first.
			const q = `SELECT id,
				wf_forced(id) FILTER (WHERE 1/(nextval('wf_inverse_a')-currval('wf_inverse_b')-2) IS NOT NULL) OVER w AS a,
				wf_forced(id) FILTER (WHERE 1/(nextval('wf_inverse_b')-currval('wf_inverse_a')-2) IS NOT NULL) OVER w AS b
				FROM (VALUES (1,1),(2,1),(3,2),(4,3)) AS input(id,g)
				WINDOW w AS (ORDER BY g GROUPS BETWEEN 1 PRECEDING AND CURRENT ROW)
				ORDER BY id`
			step := fixture.Select(q, []string{"id", "a", "b"}, []string{"INT4", "INT4", "INT4"}, [][]any{
				{int64(1), int64(3), int64(3)}, {int64(2), int64(3), int64(3)},
				{int64(3), int64(6), int64(6)}, {int64(4), int64(7), int64(7)},
			})
			for _, prepared := range []bool{false, true} {
				createAggregateRun(t, p, b, c, fixture.Select("SELECT setval('wf_inverse_a',1) AS a,setval('wf_inverse_b',1) AS b", []string{"a", "b"}, []string{"INT8", "INT8"}, [][]any{{int64(1), int64(1)}}))
				step.Prepared = prepared
				createAggregateRun(t, p, b, c, step)
				createAggregateRun(t, p, b, c, fixture.Select("SELECT currval('wf_inverse_a') AS a,currval('wf_inverse_b') AS b", []string{"a", "b"}, []string{"INT8", "INT8"}, [][]any{{int64(7), int64(7)}}))
			}
		})
	})
}

func TestReferenceWindowAggregateFilterOwnedView(t *testing.T) {
	createAggregateScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		windowFilterOwnedSetup(t, p, b, c)
		const frame = " OVER(ORDER BY id ROWS '1'::bigint PRECEDING) AS v FROM wf_owned"
		const projection = "SELECT id,wf_sum(10/x) FILTER (WHERE wf_keep(CASE WHEN '1'::wf_filter_marker=1 THEN "
		lifecycleExec(t, p, b, c,
			"CREATE DOMAIN wf_filter_marker AS integer",
			"CREATE FUNCTION wf_keep(boolean) RETURNS boolean STABLE BEGIN ATOMIC SELECT $1; END",
			"CREATE VIEW wf_owned_view AS "+projection+"keep END))"+frame)

		const q = "SELECT id,v FROM wf_owned_view ORDER BY id"
		before := movingRows(q, int64(5), int64(5), int64(2), int64(3), int64(1))
		createAggregateRun(t, p, b, c, before)
		stmt, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
		fixture.RunStep(t, p.Ctx, held, b.Recorder, before)

		lifecycleExec(t, p, b, c,
			"ALTER TABLE wf_owned RENAME COLUMN keep TO included",
			"ALTER FUNCTION wf_keep(boolean) RENAME TO wf_keep_saved",
			"CREATE FUNCTION wf_keep(boolean) RETURNS boolean STABLE BEGIN ATOMIC SELECT false; END")
		createAggregateRun(t, p, b, c, fixture.Exec("UPDATE wf_owned SET x=4,included=true WHERE id=2", 1))
		after := movingRows(q, int64(5), int64(7), int64(4), int64(3), int64(1))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, after)
		createAggregateRun(t, p, b, c, after)
		fresh := projection + "included END))" + frame + " ORDER BY id"
		createAggregateBoth(t, p, b, c, movingRows(fresh, int64(0), int64(0), int64(0), int64(0), int64(0)))

		const deparse = "SELECT pg_get_viewdef('wf_owned_view'::regclass,true) AS definition"
		definition := fixture.DeparseRelationsRead(t, p, b, c, deparse)
		compact := strings.Join(strings.Fields(definition), " ")
		_, window, found := strings.Cut(compact, " FILTER (WHERE wf_keep_saved(")
		predicate, over, hasOver := strings.Cut(window, " OVER (")
		// An analyzed domain literal can be emitted as either a base integer
		// followed by the domain cast or a quoted typed constant.
		hasDomain := strings.Contains(predicate, "1::wf_filter_marker") || strings.Contains(predicate, "'1'::wf_filter_marker")
		if !found || !hasOver || !hasDomain || !strings.Contains(predicate, "THEN included") {
			t.Fatalf("deparsed view lost the renamed FILTER or its domain cast: %q", definition)
		}
		// The stored native renderer spells out the implicit frame end.
		if !strings.Contains(over, "ROWS '1'::bigint PRECEDING)") &&
			!strings.Contains(over, "ROWS BETWEEN '1'::bigint PRECEDING AND CURRENT ROW)") {
			t.Fatalf("deparsed view lost the inline frame cast: %q", definition)
		}
		createAggregateRun(t, p, b, c, fixture.Prepared(fixture.DeparseRelationsTextStep(t, b, deparse, definition)))
	})
}
