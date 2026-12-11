package reference_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

type textGiSTSearchCase struct {
	label, sqlType, castType, class string
	values                          []string
	probe                           any
	matches                         [len(btreeGiSTSearchOperators)][]int64
	nullID                          int64
	notNullIDs                      []int64
	boundaries                      []btreeGiSTSearchProbe
}

func textGiSTStringSearch(label, sqlType string) textGiSTSearchCase {
	return textGiSTSearchCase{
		label: label, sqlType: sqlType, castType: "text", class: "gist_text_ops",
		values: []string{
			`''`, `' '`, `'A'`, `'a'`, `'ab'`, `E'ab\t'`, `'ab '`, `'ab  '`, `'ab'`, `'é'`, `NULL`,
		},
		probe: "ab",
		matches: [6][]int64{
			{1, 2, 3, 4},
			{1, 2, 3, 4, 5, 9},
			{5, 9},
			{5, 6, 7, 8, 9, 10},
			{6, 7, 8, 10},
			{1, 2, 3, 4, 6, 7, 8, 10},
		},
		nullID:     11,
		notNullIDs: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
		boundaries: []btreeGiSTSearchProbe{
			{"v = ''", []int64{1}},
			{"v < ''", nil},
			{"v = 'ab '", []int64{7}},
			{"v = 'ab  '", []int64{8}},
			{"v = E'ab\\t'", []int64{6}},
			{"v > 'é'", nil},
			{"'ab' > v", []int64{1, 2, 3, 4}},
			{"'ab' = v", []int64{5, 9}},
			{"'ab' <> v", []int64{1, 2, 3, 4, 6, 7, 8, 10}},
		},
	}
}

func TestReferenceBtreeGiSTTextSearch(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		cases := []textGiSTSearchCase{
			textGiSTStringSearch("text", "text"),
			textGiSTStringSearch("varchar", "varchar(16)"),
			{
				label: "bpchar", sqlType: "char(6)", castType: "char(6)", class: "gist_bpchar_ops",
				values: []string{`''`, `' a'`, `'a'`, `'ab'`, `'ab  '`, `E'ab\t'`, `NULL`},
				probe:  "ab",
				matches: [6][]int64{
					{1, 2, 3},
					{1, 2, 3, 4, 5},
					{4, 5},
					{4, 5, 6},
					{6},
					{1, 2, 3, 6},
				},
				nullID:     7,
				notNullIDs: []int64{1, 2, 3, 4, 5, 6},
				boundaries: []btreeGiSTSearchProbe{
					{"v = ''::char(6)", []int64{1}},
					{"v = 'ab  '::char(6)", []int64{4, 5}},
					{"v = E'ab\\t'::char(6)", []int64{6}},
					{"'ab'::char(6) > v", []int64{1, 2, 3}},
					{"'ab'::char(6) = v", []int64{4, 5}},
				},
			},
			{
				label: "bytea", sqlType: "bytea", castType: "bytea", class: "gist_bytea_ops",
				values: []string{`''::bytea`, `'\x00'::bytea`, `'\x0000'::bytea`, `'\x01'::bytea`, `'\x7f'::bytea`, `'\x80'::bytea`, `'\x80'::bytea`, `'\xff'::bytea`, `NULL`},
				probe:  []byte{0x80},
				matches: [6][]int64{
					{1, 2, 3, 4, 5},
					{1, 2, 3, 4, 5, 6, 7},
					{6, 7},
					{6, 7, 8},
					{8},
					{1, 2, 3, 4, 5, 8},
				},
				nullID:     9,
				notNullIDs: []int64{1, 2, 3, 4, 5, 6, 7, 8},
				boundaries: []btreeGiSTSearchProbe{
					{"v = ''::bytea", []int64{1}},
					{"v = '\\x00'::bytea", []int64{2}},
					{"v = '\\x0000'::bytea", []int64{3}},
					{"v < ''::bytea", nil},
					{"v > '\\xff'::bytea", nil},
					{"'\\x80'::bytea > v", []int64{1, 2, 3, 4, 5}},
					{"'\\x80'::bytea = v", []int64{6, 7}},
				},
			},
		}
		for _, tc := range cases {
			table := "tg_search_" + tc.label
			run(fixture.Exec("CREATE TABLE "+table+"(id int4 NOT NULL,v "+tc.sqlType+")", 0))
			tuples := make([]string, len(tc.values))
			for i, val := range tc.values {
				tuples[i] = fmt.Sprintf("(%d,%s)", i+1, val)
			}
			run(fixture.Exec("INSERT INTO "+table+" VALUES "+strings.Join(tuples, ","), int64(len(tuples))))
			held := make([]fixture.HeldStatement, len(btreeGiSTSearchOperators))
			for i, op := range btreeGiSTSearchOperators {
				held[i] = classHeld(t, p, conn, "SELECT id FROM "+table+" WHERE v "+op+" $1::"+tc.castType+" ORDER BY id")
			}
			check := func() {
				for i, op := range btreeGiSTSearchOperators {
					step := btreeGiSTSearchIDs(b, table, "v "+op+" $1::"+tc.castType, tc.matches[i], tc.probe)
					classRoutes(t, p, b, conn, step)
					fixture.RunStep(t, p.Ctx, held[i], b.Recorder, step)
					nilStep := btreeGiSTSearchIDs(b, table, "v "+op+" $1::"+tc.castType, nil, nil)
					fixture.RunStep(t, p.Ctx, held[i], b.Recorder, nilStep)
				}
				for _, probe := range tc.boundaries {
					classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, probe.predicate, probe.ids))
				}
				classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v <> NULL::"+tc.castType, nil))
				classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v IS NULL", []int64{tc.nullID}))
				classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v IS NOT NULL", tc.notNullIDs))
			}
			check()
			if tc.label == "varchar" {
				run(fixture.Exec("CREATE INDEX "+table+"_g ON "+table+" USING gist(v)", 0))
			} else {
				run(fixture.Exec("CREATE INDEX "+table+"_g ON "+table+" USING gist(v "+tc.class+")", 0))
			}
			run(fixture.Exec("SET enable_seqscan=off", 0))
			check()
			run(fixture.Exec("RESET enable_seqscan", 0))
		}
		textGiSTCollationAndCrossClass(t, p, b, conn, run)
		textGiSTSearchChanges(t, p, b, conn, run)
	})
}

func textGiSTCollationAndCrossClass(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	run(fixture.Exec(`CREATE TABLE tg_coll(id int4 NOT NULL,v text)`, 0))
	run(fixture.Exec(`INSERT INTO tg_coll VALUES (1,'A'),(2,'a'),(3,'ab'),(4,'ab '),(5,NULL)`, 5))
	run(fixture.Exec(`CREATE INDEX tg_coll_c ON tg_coll USING gist(v COLLATE "C")`, 0))
	for _, setting := range []string{"SET enable_seqscan=off", "RESET enable_seqscan"} {
		run(fixture.Exec(setting, 0))
		classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, "tg_coll", `v COLLATE "C" = 'ab'`, []int64{3}))
		classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, "tg_coll", `v COLLATE "C" < 'a'`, []int64{1}))
		classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, "tg_coll", `v COLLATE "POSIX" = 'ab'`, []int64{3}))
		classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, "tg_coll", `v = 'ab'`, []int64{3}))
	}

	// text indexed with gist_bpchar_ops must still use text equality (trailing spaces distinct).
	run(fixture.Exec(`CREATE TABLE tg_text_bpchar(id int4 NOT NULL,v text)`, 0))
	run(fixture.Exec(`INSERT INTO tg_text_bpchar VALUES (1,'ab'),(2,'ab  '),(3,NULL)`, 3))
	run(fixture.Exec(`CREATE INDEX tg_text_bpchar_g ON tg_text_bpchar USING gist(v gist_bpchar_ops)`, 0))
	for _, setting := range []string{"SET enable_seqscan=off", "RESET enable_seqscan"} {
		run(fixture.Exec(setting, 0))
		classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, "tg_text_bpchar", `v = 'ab'`, []int64{1}))
		classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, "tg_text_bpchar", `v = 'ab  '`, []int64{2}))
	}
}

func textGiSTSearchChanges(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	for _, table := range []string{"tg_search_text", "tg_search_varchar"} {
		step := func(arg any, ids ...int64) fixture.Step {
			return btreeGiSTSearchIDs(b, table, "v = $1::text", ids, arg)
		}
		held := classHeld(t, p, conn, step(nil).Query)
		checkHeld := func(arg any, ids ...int64) { fixture.RunStep(t, p.Ctx, held, b.Recorder, step(arg, ids...)) }
		run(fixture.Exec("SET enable_seqscan=off", 0))
		checkHeld("ab", 5, 9)
		checkHeld(nil)

		run(fixture.Exec("INSERT INTO "+table+" VALUES (12,'ab')", 1))
		run(fixture.Exec("UPDATE "+table+" SET v='zz' WHERE id=9", 1))
		run(fixture.Exec("DELETE FROM "+table+" WHERE id=7", 1))
		checkHeld("ab", 5, 12)
		checkHeld("zz", 9)

		run(fixture.Exec("BEGIN", 0))
		inTx := true
		defer func() {
			if inTx {
				conn.ExecContext(p.Ctx, "ROLLBACK")
			}
		}()
		run(fixture.Exec("UPDATE "+table+" SET v='ab' WHERE id=1", 1))
		run(fixture.Exec("DELETE FROM "+table+" WHERE id=5", 1))
		run(fixture.Exec("INSERT INTO "+table+" VALUES (13,'ab')", 1))
		classRoutes(t, p, b, conn, step("ab", 1, 12, 13))
		checkHeld("ab", 1, 12, 13)
		run(fixture.Exec("ROLLBACK", 0))
		inTx = false
		checkHeld("ab", 5, 12)
		run(fixture.Exec("RESET enable_seqscan", 0))
	}
}

func TestReferenceBtreeGiSTTextExclusion(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))

		// Canonical zoo example for both text and varchar(16).
		for _, tc := range []struct {
			table, constraint, animalType, cast string
		}{
			{"tg_zoo_text", "tg_zoo_text_excl", "text", "text"},
			{"tg_zoo_varchar", "tg_zoo_varchar_excl", "varchar(16)", "varchar(16)"},
		} {
			run(fixture.Prepared(fixture.Exec(fmt.Sprintf(
				`CREATE TABLE %s(id integer NOT NULL,cage integer,animal %s,CONSTRAINT %s EXCLUDE USING gist(cage WITH =,animal WITH <>))`,
				tc.table, tc.animalType, tc.constraint), 0)))
			insert := fmt.Sprintf("INSERT INTO %s VALUES($1,$2::integer,$3::%s)", tc.table, tc.cast)
			held := classHeld(t, p, conn, insert)
			put := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, held, b.Recorder, s) }

			run(fixture.Exec(insert, 1, 1, 123, "zebra"))
			put(fixture.Exec(insert, 1, 2, 123, "zebra"))
			d := fixture.ExclusionReferenceConflict(tc.table, tc.constraint, "cage, animal", "123, lion", "123, zebra")
			conflict := fixture.ErrorDiagnostic(insert, d, 3, 123, "lion")
			conflict.ErrorStage = "execute"
			both(conflict)
			put(conflict)

			run(fixture.Prepared(fixture.Exec("INSERT INTO "+tc.table+" VALUES(3,124,'lion'),(4,123,NULL),(5,NULL,'lion')", 3)))
			both(fixture.ErrorDiagnostic("UPDATE "+tc.table+" SET animal='lion' WHERE id=2", d))
			run(fixture.Prepared(fixture.Exec("DELETE FROM "+tc.table+" WHERE cage=$1 AND animal='zebra'", 2, 123)))
			put(fixture.Exec(insert, 1, 6, 123, "lion"))
			both(fixture.Select("SELECT id,cage,animal FROM "+tc.table+" ORDER BY id",
				[]string{"id", "cage", "animal"}, []string{"INT4", "INT4", strings.ToUpper(strings.Split(tc.animalType, "(")[0])},
				[][]any{{int64(3), int64(124), "lion"}, {int64(4), int64(123), nil}, {int64(5), nil, "lion"}, {int64(6), int64(123), "lion"}}))
		}

		// bpchar: trailing spaces collide, trailing tab and NULLs do not.
		run(fixture.Exec(`CREATE TABLE tg_excl_bpchar(id integer NOT NULL,c char(6),CONSTRAINT tg_excl_bpchar_c EXCLUDE USING gist(c WITH =))`, 0))
		run(fixture.Prepared(fixture.Exec(`INSERT INTO tg_excl_bpchar VALUES(1,'ab'),(2,E'ab\t'),(3,NULL),(4,NULL)`, 4)))
		both(fixture.ErrorDiagnostic(`INSERT INTO tg_excl_bpchar VALUES(5,'ab  ')`,
			fixture.ExclusionReferenceConflict("tg_excl_bpchar", "tg_excl_bpchar_c", "c", "ab    ", "ab    ")))
		both(fixture.Select(`SELECT id,c FROM tg_excl_bpchar ORDER BY id`, []string{"id", "c"}, []string{"INT4", "BPCHAR"},
			[][]any{{int64(1), "ab    "}, {int64(2), "ab\t   "}, {int64(3), nil}, {int64(4), nil}}))

		// bytea: WITH = and (g WITH =, b WITH <>).
		run(fixture.Exec(`CREATE TABLE tg_excl_bytea(id integer NOT NULL,b bytea,CONSTRAINT tg_excl_bytea_c EXCLUDE USING gist(b WITH =))`, 0))
		run(fixture.Prepared(fixture.Exec(`INSERT INTO tg_excl_bytea VALUES(1,''::bytea),(2,'\x00'::bytea),(3,'\x0000'::bytea),(4,NULL),(5,NULL)`, 5)))
		both(fixture.ErrorDiagnostic(`INSERT INTO tg_excl_bytea VALUES(6,'\x00'::bytea)`,
			fixture.ExclusionReferenceConflict("tg_excl_bytea", "tg_excl_bytea_c", "b", `\x00`, `\x00`)))

		run(fixture.Exec(`CREATE TABLE tg_excl_bytea_ne(id integer NOT NULL,g integer,b bytea,CONSTRAINT tg_excl_bytea_ne_c EXCLUDE USING gist(g WITH =,b WITH <>))`, 0))
		run(fixture.Exec(`INSERT INTO tg_excl_bytea_ne VALUES(1,1,'\x00'::bytea),(2,1,'\x00'::bytea),(3,2,'\x01'::bytea),(4,1,NULL)`, 4))
		both(fixture.ErrorDiagnostic(`INSERT INTO tg_excl_bytea_ne VALUES(5,1,'\x01'::bytea)`,
			fixture.ExclusionReferenceConflict("tg_excl_bytea_ne", "tg_excl_bytea_ne_c", "g, b", `1, \x01`, `1, \x00`)))
	})
}
