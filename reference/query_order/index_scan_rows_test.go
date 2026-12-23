package reference_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

type indexScanCase struct {
	where string
	args  []any
}

// scan runs all cases through an index and then all without one, which must
// give the same rows, in stuntgres in the same order, and the same rows as
// PostgreSQL. Unless index is empty, every lookup in stuntgres must use it.
func (o indexLookupOracle) scan(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, key, index string, cases []indexScanCase) {
	t.Helper()
	results := make([][2][]string, len(cases))
	for i, preferred := range []bool{true, false} {
		indexLookupPrefer(t, p, b, c, preferred)
		for j, tc := range cases {
			query := "SELECT id::text FROM look WHERE " + tc.where
			if preferred && index != "" && !b.PG {
				indexLookupScan(t, indexLookupPlan(t, p, c, "EXPLAIN (COSTS OFF) "+query, tc.args...), index, "look")
			}
			rows, err := indexLookupStrings(p, c, query, tc.args...)
			if err != nil {
				t.Fatal(query, tc.args, err)
			}
			results[j][i] = rows
		}
	}
	for j, tc := range cases {
		on, off := results[j][0], results[j][1]
		bag := slices.Sorted(slices.Values(off))
		if b.PG {
			slices.Sort(on)
			off = bag
		}
		if !slices.Equal(on, off) {
			t.Errorf("%s %v\nindex on:  %v\nindex off: %v", tc.where, tc.args, on, off)
		}
		name := key + tc.where + fmt.Sprint(tc.args)
		if other, ok := o[name]; !ok {
			o[name] = bag
		} else if !slices.Equal(bag, other) {
			t.Errorf("%s %v = %v, the other server returned %v", tc.where, tc.args, bag, other)
		}
	}
}

func indexScanConditions() []indexScanCase {
	var cases []indexScanCase
	add := func(where string, args ...any) { cases = append(cases, indexScanCase{where, args}) }
	for _, operator := range []string{"<", "<=", "=", ">=", ">"} {
		for _, end := range []string{"0", "2", "9", "NULL", "3000000000", "-3000000000", "2::smallint"} {
			add("a " + operator + " " + end)
			add(end + " " + operator + " a")
		}
		add("a "+operator+" $1", int64(2))
		add("a "+operator+" $1", nil)
		add("a = 1 AND b " + operator + " 2")
		add("a = 1 AND b " + operator + " 2 AND b < 3 AND b > 0")
		add("a = 1 AND c " + operator + " 'v'")
		add("a > 1 AND b " + operator + " 2 AND c = 'v'")
		add("a IS NULL AND b " + operator + " 2")
		add("a IN (0, 2, 3) AND b " + operator + " 2")
	}
	for _, operator := range []string{"<", "<=", ">=", ">"} {
		for _, row := range []string{"(1, 2)", "(1, NULL)", "(NULL, 1)", "(1, 3000000000)", "(1, -3000000000)", "(3000000000, 1)", "(-3000000000, 1)"} {
			add("(a, b) " + operator + " " + row)
			add(row + " " + operator + " (a, b)")
		}
		add("(a, b) "+operator+" ($1, $2)", int64(2), int64(1))
		add("(a, b, c) " + operator + " (1, 2, 'v')")
		add("(a, c) " + operator + " (1, 'v')")
		add("(a, id) " + operator + " (1, 50)")
		add("(a, 2) " + operator + " (1, b)")
		add("(a, a) " + operator + " (1, 2)")
		add("(a, b) " + operator + " (1, id)")
		add("a = 1 AND (b, c) " + operator + " (1, 'v')")
		add("a = 1 AND (a, b) " + operator + " (1, 2)")
		add("(a, b) " + operator + " (1, 2) AND a < 3 AND a > 0")
		add("(a, b) " + operator + " (1, 2) AND (a, b) <> (2, 2) AND (a, b) > (0, 1)")
		add("a IN (0, 1, 2) AND (b, c) " + operator + " (1, 'v')")
	}
	for _, where := range []string{
		"a IS NULL", "a IS NOT NULL", "a IS NULL AND b IS NULL", "a IS NOT NULL AND b IS NULL", "a = 1 AND b IS NULL AND c IS NOT NULL",
		"a = 1 AND b IS NOT NULL", "a IS NULL AND a = 1", "a IS NULL AND a IS NOT NULL", "a IS NULL AND c = 'v'",
		"a BETWEEN 1 AND 2", "a BETWEEN 2 AND 1", "a BETWEEN 1 AND NULL", "a = 1 AND b BETWEEN 1 AND 2", "a BETWEEN 1 AND 2 AND b BETWEEN 1 AND 2",
		"a > 1 AND a < 2", "a > 2 AND a < 1", "a >= 2 AND a <= 2", "a > 0 AND a > 1 AND a >= 0 AND a <= 3 AND a < 3",
		"a = 1 AND a = 2", "a = 1 AND a = 1", "a = 1 AND a > 1", "a = 2 AND a > 1 AND a < 9",
		"a IN (1, 3)", "a IN (3, 1, NULL, 1, 9)", "a IN (NULL, NULL)", "a IN (1, 3000000000)", "a IN (-3000000000, 3000000000)",
		"a = ANY ('{3,1,1,NULL}')", "a = ANY ('{}')", "a = ANY (NULL::integer[])", "a = ANY ('{{3,1},{NULL,0}}')", "a = ANY (ARRAY[2, 1 + 1, 0])",
		"a IN (1, 2) AND b IN (3, 1, 1)", "a IN (1, 2) AND b IS NULL", "a IN (1, 2, 3) AND a IN (3, 2, 7)", "a IN (1, 2) AND b = 1 AND c IN ('v', 'w')",
		"a IN (1, 2) AND b IN (1, 2) AND c > 'v'", "a IN (1, 2) AND a > 1", "a = 1 AND b IN (NULL, 2)", "a = 1 AND a IN (1, 2)",
	} {
		add(where)
	}
	wide := func(n int) string { // An array of n elements, some of them in the table.
		return "{" + strings.Trim(strings.Join(strings.Fields(fmt.Sprint(slices.Collect(func(yield func(int) bool) {
			for i := range n {
				if !yield(i - n/2) {
					return
				}
			}
		}))), ","), "[]") + "}"
	}
	for _, array := range []any{"{1,3}", "{3,1,1,NULL}", "{NULL}", "{}", nil, "{{0,1},{2,9}}", wide(2000)} {
		add("a = ANY ($1::integer[])", array)
		add("a = ANY ($1::bigint[]) AND b = 2", array)
		add("a = 1 AND b = ANY ($1::integer[])", array)
		add("a = ANY ($1::integer[]) AND b > 1", array)
	}
	// Too many combinations for one search each.
	add("a = ANY ($1::integer[]) AND b = ANY ($2::integer[])", wide(40), wide(41))
	add("a = ANY ($1::integer[]) AND b = ANY ($2::integer[]) AND b < 2", wide(2000), "{1,2}")
	add("a = ANY ($1::integer[]) AND b = ANY ($2::integer[]) AND c = ANY ($3::text[])", wide(20), wide(20), "{v,w,x}")
	add("a = ANY ($1::integer[]) AND b = ANY ($2::integer[]) AND c = ANY ($3::text[])", wide(20), wide(60), "{v,w,x}")
	return cases
}

func TestReferenceIndexScanRows(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run("CREATE TABLE look (id integer, a integer, b bigint, c text)", 0)
			run(`INSERT INTO look SELECT i, nullif(i % 5, 4), nullif(i / 5 % 5, 4), (ARRAY['v', 'w', NULL])[i / 25 % 3 + 1] FROM generate_series(1, 150) AS g(i)`, 150)
			for _, order := range []string{"a, b, c", "a DESC, b DESC, c DESC", "a NULLS FIRST, b NULLS FIRST, c", "a DESC NULLS LAST, b, c DESC", "a, b DESC NULLS LAST, c"} {
				t.Run(order, func(t *testing.T) {
					run("CREATE INDEX look_keys ON look ("+order+")", 0)
					defer run("DROP INDEX look_keys", 0)
					run("ANALYZE look", 0)
					oracle.scan(t, p, b, c, "", "look_keys", indexScanConditions())
				})
			}
			t.Run("conditions left to the filter", func(t *testing.T) {
				run("CREATE INDEX look_keys ON look (a)", 0)
				defer run("DROP INDEX look_keys", 0)
				run("CREATE FUNCTION look_less(integer, integer) RETURNS boolean LANGUAGE sql IMMUTABLE AS 'SELECT $1 OPERATOR(pg_catalog.>) $2'", 0)
				run("CREATE SCHEMA look_own", 0)
				defer run("DROP SCHEMA look_own CASCADE", 0)
				run("CREATE OPERATOR look_own.< (LEFTARG = integer, RIGHTARG = integer, FUNCTION = look_less)", 0)
				var cases []indexScanCase
				for _, where := range []string{"a NOT IN (1, 2)", "a <> 1", "a < ANY ('{1,2}')", "a = ALL ('{1,1}')", "a IN (1, b)", "a NOT BETWEEN 1 AND 2",
					"a BETWEEN SYMMETRIC 2 AND 1", "a OPERATOR(look_own.<) 1", "a < 1.5", "a IN (1, 2.0)", "(a, b) IN ((1, 2), (2, 1))", "(a, b) <> (1, 2)", "a = 1 OR a > 2",
					"b > 1", "b IS NULL", "NOT a > 1", "a IS DISTINCT FROM 1", "a IS NOT DISTINCT FROM NULL"} {
					cases = append(cases, indexScanCase{where: where})
				}
				oracle.scan(t, p, b, c, "", "", cases)
			})
		})
	}
}

// Every key type orders its values, special ones included, as its operators do.
func TestReferenceIndexScanTypes(t *testing.T) {
	p, oracle := fixture.NewScenario(t), indexLookupOracle{}
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run("SET TIME ZONE 'UTC'", 0)
			for _, tc := range []struct {
				typ, collate string
				values       []string
				other        []string // Only as operands.
				operand      string   // The type of the operands, if another one.
			}{
				{typ: "boolean", values: []string{"f", "t"}},
				{typ: `"char"`, values: []string{"a", "B", "~", ""}},
				{typ: "name", values: []string{"a", "B", "a b", ""}},
				{typ: "oid", values: []string{"0", "7", "2147483648", "4294967295"}},
				{typ: "smallint", values: []string{"-32768", "-1", "0", "32767"}},
				{typ: "smallint", values: []string{"-32768", "-1", "0", "32767"}, other: []string{"-32769", "32768"}, operand: "integer"},
				{typ: "integer", values: []string{"-2147483648", "0", "2147483647"}, other: []string{"-2147483649", "2147483648"}, operand: "bigint"},
				{typ: "bigint", values: []string{"-9223372036854775808", "0", "5", "9223372036854775807"}},
				{typ: "bigint", values: []string{"-32768", "0", "5"}, other: []string{"7"}, operand: "smallint"},
				{typ: "real", values: []string{"-Infinity", "-1.5", "-0", "0", "1e-30", "Infinity", "NaN"}},
				{typ: "double precision", values: []string{"-Infinity", "-1.5", "-0", "0", "1e-300", "Infinity", "NaN"}},
				{typ: "numeric", values: []string{"-Infinity", "-1.5", "0", "0.00", "1.5", "1.500", "1e40", "Infinity", "NaN"}},
				{typ: "text", collate: `"C"`, values: []string{"", "A", "a", "a ", "ab", "é", "z"}, other: []string{"b"}},
				{typ: "text", collate: `"POSIX"`, values: []string{"", "A", "a", "a ", "ab", "é", "z"}, other: []string{"b"}},
				{typ: "varchar(5)", collate: `"C"`, values: []string{"", "A", "a", "a ", "ab", "é", "z"}, other: []string{"longer than five"}, operand: "text"},
				{typ: "char(4)", collate: `"C"`, values: []string{"", "A", "a", "ab"}, other: []string{"a   ", "b"}, operand: "bpchar"},
				{typ: "bytea", values: []string{`\x`, `\x00`, `\x00ff`, `\x61`, `\xff`}},
				{typ: "uuid", values: []string{"00000000-0000-0000-0000-000000000000", "7fffffff-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff"}},
				{typ: "date", values: []string{"-infinity", "0044-03-15 BC", "2000-01-01", "infinity"}, other: []string{"1999-12-31"}},
				{typ: "time", values: []string{"00:00", "12:30:00.000001", "24:00"}},
				{typ: "timetz", values: []string{"00:00+00", "12:00+02", "12:00+00", "10:00+00", "14:00+02"}},
				{typ: "timestamp", values: []string{"-infinity", "2000-01-01", "2000-01-01 00:00:00.000001", "infinity"}},
				{typ: "timestamptz", values: []string{"-infinity", "2000-01-01 00:00+00", "2000-01-01 02:00+02", "2000-01-01 01:00+00", "infinity"}},
				{typ: "interval", values: []string{"-1 day", "0", "30 days", "1 mon", "720 hours", "1 year"}},
			} {
				operand := tc.typ
				if tc.operand != "" {
					operand = tc.operand
				}
				t.Run(tc.typ+tc.collate+" with "+operand, func(t *testing.T) {
					column := tc.typ
					if tc.collate != "" {
						column += " COLLATE " + tc.collate
					}
					run("CREATE TABLE look (id integer, k "+column+", n integer)", 0)
					defer run("DROP TABLE look", 0)
					for i, value := range tc.values {
						run(fmt.Sprintf("INSERT INTO look VALUES (%d, '%s', 1), (%d, '%s', 2)", i, value, i+100, value), 2)
					}
					run("INSERT INTO look VALUES (50, NULL, 1), (51, NULL, 2)", 2)
					literals := make([]string, 0, len(tc.values)+len(tc.other))
					for _, value := range append(slices.Clone(tc.values), tc.other...) {
						literals = append(literals, fmt.Sprintf("'%s'::%s", value, operand))
					}
					cases := []indexScanCase{{where: "k IS NULL"}, {where: "k IS NOT NULL"}, {where: "k IS NULL AND n > 1"},
						{where: "k IN (" + strings.Join(literals, ", ") + ")"}, {where: "k = ANY (ARRAY[" + strings.Join(literals, ", ") + ", NULL])"}}
					for i, literal := range literals {
						for _, operator := range []string{"<", "<=", "=", ">=", ">"} {
							cases = append(cases, indexScanCase{where: "k " + operator + " " + literal}, indexScanCase{where: literal + " " + operator + " k"})
							if operator != "=" {
								cases = append(cases, indexScanCase{where: "(k, n) " + operator + " (" + literal + ", 1)"})
							}
						}
						cases = append(cases, indexScanCase{where: "k > " + literals[0] + " AND k <= " + literal}, indexScanCase{where: "k IN (" + literals[i/2] + ", " + literal + ") AND n = 2"})
					}
					for _, order := range []string{"k, n", "k DESC NULLS LAST, n DESC"} {
						run("CREATE INDEX look_keys ON look ("+order+")", 0)
						oracle.scan(t, p, b, c, column+operand, "look_keys", cases)
						// Rows alone cannot tell an index from a silent full scan.
						for _, where := range []string{"k > " + literals[0], "k IN (" + literals[0] + ", " + literals[1] + ")"} {
							if b.PG {
								break
							}
							rows, err := indexLookupStrings(p, c, "SELECT id::text FROM look WHERE "+where)
							if err != nil {
								t.Fatal(err)
							}
							indexLookupPrefer(t, p, b, c, true)
							indexScanActual(t, p, c, "look_keys", "look", fmt.Sprint(len(rows)), "SELECT id FROM look WHERE "+where)
							indexLookupPrefer(t, p, b, c, false)
						}
						run("DROP INDEX look_keys", 0)
					}
					if tc.collate == "" {
						return
					}
					run("CREATE INDEX look_keys ON look (k COLLATE \"default\")", 0)
					oracle.scan(t, p, b, c, column+operand, "", cases)
				})
			}
			// A nondeterministic collation would need its own proof that a lookup
			// finds what the filter accepts.
			if !b.PG {
				_, err := c.ExecContext(p.Ctx, "CREATE COLLATION look_ci (provider = icu, locale = 'und-u-ks-level2', deterministic = false)")
				if err == nil || fixture.ExtractDiagnostic(t, err).Code != "0A000" {
					t.Fatal("created a nondeterministic collation", err)
				}
			}
		})
	}
}
