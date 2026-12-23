package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// plRecordSetup creates one function per way to read a record. Each assigns a
// record of the integer type pl_ta, the text type pl_tb or no named type.
func plRecordSetup() []plReuseStep {
	steps := []plReuseStep{
		{exec: "CREATE TYPE pl_ta AS (x integer)"}, {exec: "CREATE TYPE pl_tb AS (x text)"},
		{exec: "CREATE FUNCTION pl_op(integer, integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT 1'"},
		{exec: "CREATE OPERATOR public.#### (LEFTARG = integer, RIGHTARG = integer, FUNCTION = pl_op)"},
	}
	for _, f := range [][2]string{{"pl_field", "r.x::text"}, {"pl_selected", "(r).x::text"}, {"pl_whole", "r::text"}} {
		steps = append(steps, plReuseStep{exec: "CREATE FUNCTION " + f[0] + "(k text) RETURNS text LANGUAGE plpgsql AS $$DECLARE r record; BEGIN IF k = 'a' THEN r := ROW(1)::pl_ta; ELSIF k = 'b' THEN r := ROW('2')::pl_tb; ELSE SELECT 3 AS x INTO r; END IF; RETURN " + f[1] + "; END$$"})
	}
	return steps
}

// plRecordCalls reads the record with every function of plRecordSetup.
func plRecordCalls(kind, value string) []plReuseStep {
	return []plReuseStep{
		{call: "pl_field('" + kind + "')", want: value},
		{call: "pl_selected('" + kind + "')", want: value},
		{call: "pl_whole('" + kind + "')", want: "(" + value + ")"},
	}
}

// plRecordRejected reads a changed record, which PostgreSQL rejects by the type
// of the field or of the whole record. An empty field type is accepted.
func plRecordRejected(kind, value, field, record string) []plReuseStep {
	steps := plRecordCalls(kind, value)
	reject := func(step *plReuseStep, function, parameter, was string) {
		step.pgFailure = plReuseFailure("42804", "type of parameter "+parameter+" does not match that when preparing the plan ("+was+")", "PL/pgSQL function "+function+"(text) line 1 at RETURN")
	}
	if field != "" {
		reject(&steps[0], "pl_field", "4 ("+field+")", "integer")
	}
	reject(&steps[1], "pl_selected", "3 ("+record+")", "pl_ta")
	reject(&steps[2], "pl_whole", "3 ("+record+")", "pl_ta")
	return steps
}

// plRecordGrant reads the first type after a GRANT that changes nothing, inside
// the transaction or subtransaction from begin to end.
func plRecordGrant(begin, end string) []plReuseStep {
	steps := append([]plReuseStep{{exec: begin}, {exec: "GRANT USAGE ON SCHEMA public TO public"}}, plRecordCalls("a", "1")...)
	return append(steps, plReuseStep{exec: end})
}

// PostgreSQL analyzes every expression again after a change of a schema, an
// operator or a foreign-data wrapper, so a record of another type is accepted.
func TestReferencePLpgSQLExpressionRecordCatalogChange(t *testing.T) {
	for _, tc := range []struct {
		name            string
		change, cleanup []plReuseStep
	}{
		{name: "grant_schema", change: []plReuseStep{{exec: "GRANT USAGE ON SCHEMA public TO public"}}},
		{name: "create_operator", change: []plReuseStep{{exec: "CREATE OPERATOR public.#### (LEFTARG = bigint, RIGHTARG = integer, FUNCTION = int84pl)"}}},
		{name: "drop_operator", change: []plReuseStep{{exec: "DROP OPERATOR public.#### (integer, integer)"}}},
		{name: "rolled_back_drop", change: []plReuseStep{{exec: "BEGIN"}, {exec: "DROP OPERATOR public.#### (integer, integer)"}, {exec: "ROLLBACK"}}},
		// The end of a transaction or subtransaction with a definition command
		// counts too, also when an expression ran after the command.
		{name: "used_then_committed", change: plRecordGrant("BEGIN", "COMMIT")},
		{name: "used_then_rolled_back", change: plRecordGrant("BEGIN", "ROLLBACK")},
		{
			name:    "used_then_rolled_back_to_savepoint",
			change:  append([]plReuseStep{{exec: "BEGIN"}}, plRecordGrant("SAVEPOINT s", "ROLLBACK TO s")...),
			cleanup: []plReuseStep{{exec: "COMMIT"}},
		},
		{name: "used_in_exception_block", change: []plReuseStep{{exec: "DO $$BEGIN BEGIN GRANT USAGE ON SCHEMA public TO public; PERFORM pl_field('a'), pl_selected('a'), pl_whole('a'); RAISE division_by_zero; EXCEPTION WHEN division_by_zero THEN NULL; END; END$$"}}},
		{
			name:    "foreign_data_wrapper",
			change:  []plReuseStep{{exec: "CREATE FOREIGN DATA WRAPPER pl_reuse_fdw"}},
			cleanup: []plReuseStep{{exec: "DROP FOREIGN DATA WRAPPER pl_reuse_fdw"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				plReuseSteps(t, p, b, c, plRecordSetup())
				plReuseSteps(t, p, b, c, plRecordCalls("a", "1"))
				plReuseSteps(t, p, b, c, tc.change)
				plReuseSteps(t, p, b, c, plRecordCalls("b", "2"))
				plReuseSteps(t, p, b, c, tc.cleanup)
			})
		})
	}
}

// A changed record is analyzed again, whatever came before it, and never fails
// with 42804. PostgreSQL fails while it keeps its plan.
func TestReferencePLpgSQLExpressionRecordChangedType(t *testing.T) {
	grant := plReuseStep{exec: "GRANT USAGE ON SCHEMA public TO public"}
	join := func(parts ...[]plReuseStep) (all []plReuseStep) {
		for _, part := range parts {
			all = append(all, part...)
		}
		return all
	}
	a, b := plRecordCalls("a", "1"), plRecordRejected("b", "2", "text", "pl_tb")
	for _, tc := range []struct {
		name  string
		steps []plReuseStep
	}{
		{"named", join(a, b, a, a)},
		{"anonymous", join(a, plRecordRejected("none", "3", "", "record"), b, a, a)},
		{"table_created", join(a, []plReuseStep{{exec: "CREATE TABLE pl_other(v integer)"}}, b, a, a)},
		{"settled_after_grant", join(a, b, []plReuseStep{grant}, a, b, a)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				plReuseSteps(t, p, b, c, plRecordSetup())
				plReuseSteps(t, p, b, c, tc.steps)
			})
		})
	}
	// PostgreSQL has one plan per argument type of a polymorphic function.
	t.Run("polymorphic", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			plReuseSteps(t, p, b, c, plRecordSetup())
			rejected := plReuseFailure("42804", "type of parameter 5 (text) does not match that when preparing the plan (integer)", "PL/pgSQL function pl_poly(integer,anyelement) line 1 at RETURN")
			plReuseSteps(t, p, b, c, []plReuseStep{
				{exec: "CREATE FUNCTION pl_poly(k integer, a anyelement) RETURNS text LANGUAGE plpgsql AS $$DECLARE r record; BEGIN IF k = 1 THEN r := ROW(1)::pl_ta; ELSE r := ROW('2')::pl_tb; END IF; RETURN r.x::text; END$$"},
				{call: "pl_poly(1, 0)", want: "1"},
				{call: "pl_poly(1, 'a'::text)", want: "1"},
				{call: "pl_poly(2, 0)", want: "2", pgFailure: rejected},
				{call: "pl_poly(1, 0)", want: "1"},
				{call: "pl_poly(2, 'a'::text)", want: "2", pgFailure: rejected},
			})
		})
	})
}
