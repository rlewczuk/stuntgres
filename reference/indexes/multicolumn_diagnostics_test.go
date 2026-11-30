package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

const multicolumnGiSTWrongClass = `operator class "range_ops" does not accept data type point`

func TestReferenceIndexMulticolumnDiagnostics(t *testing.T) {
	// REL_18_6 DefineIndex checks method capabilities before binding the keys.
	t.Run("method", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			conn, run := classConn(t, p, b)
			multicolumnGINSeed(run)
			brinIndexSeed(run)
			for _, tc := range []struct{ name, table, definition, code, message string }{
				{"unknown", "mc_gin", `mc_missing(a,v)`, "42704", `access method "mc_missing" does not exist`},
				{"hash_before_missing_key", "t", `hash(n,missing)`, "0A000", `access method "hash" does not support multicolumn indexes`},
				{"spgist_before_missing_key", "t", `spgist(n,missing)`, "0A000", `access method "spgist" does not support multicolumn indexes`},
			} {
				t.Run(tc.name, func(t *testing.T) {
					q := "/*é*/ CREATE INDEX mc_bad ON " + tc.table + " USING " + tc.definition
					ginUtilityError(t, p, b, conn, q, fixture.ControlsReferenceDiagnostic(tc.code, tc.message))
					multicolumnIndexAbsent(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }, tc.table, "mc_bad")
				})
			}
			run(fixture.Exec("CREATE INDEX mc_bad ON t USING "+multicolumnBRINDefinition, 0))
			run(fixture.Exec("DROP INDEX mc_bad", 0))
		})
	})

	// ComputeIndexAttrs binds a key's class before checking its order, then
	// proceeds to the next key. These release diagnostics have no position.
	const gistDirection = `access method "gist" does not support ASC/DESC options`
	type indexError struct{ name, definition, code, message, hint string }
	for _, group := range []struct {
		method, table, definition string
		seed                      func(func(fixture.Step))
		cases                     []indexError
	}{
		{
			method: "gin", table: "mc_gin", definition: multicolumnGINDefinition, seed: multicolumnGINSeed,
			cases: []indexError{
				{"missing_key", `gin(a,missing)`, "42703", `column "missing" does not exist`, ""},
				{"no_default_class", `gin(a,id)`, "42704", `data type integer has no default operator class for access method "gin"`, compoundMissingDefaultHint},
				{"class_for_other_method", `gin(a,v pg_catalog.int4_ops)`, "42704", `operator class "pg_catalog.int4_ops" does not exist for access method "gin"`, ""},
				{"incompatible_class", `gin(a,v array_ops)`, "42804", `operator class "array_ops" does not accept data type tsvector`, ""},
				{"direction", `gin(a,v DESC)`, "0A000", `access method "gin" does not support ASC/DESC options`, ""},
			},
		},
		{
			method: "gist", table: "mc_gist", definition: multicolumnGiSTDefinition, seed: multicolumnGiSTSeed,
			cases: []indexError{
				{"class_before_direction", `gist(r,p missing_ops DESC)`, "42704", `operator class "missing_ops" does not exist for access method "gist"`, ""},
				{"class_before_null_placement", `gist(r,p range_ops NULLS FIRST)`, "42804", multicolumnGiSTWrongClass, ""},
				{"first_missing_before_later_direction", `gist(missing,p DESC)`, "42703", `column "missing" does not exist`, ""},
				{"first_direction_before_later_class", `gist(r DESC,p missing_ops)`, "0A000", gistDirection, ""},
				{"direction", `gist(r,p DESC)`, "0A000", gistDirection, ""},
				{"null_placement", `gist(r,p NULLS FIRST)`, "0A000", `access method "gist" does not support NULLS FIRST/LAST options`, ""},
			},
		},
		{
			method: "brin", table: "t", definition: multicolumnBRINDefinition, seed: brinIndexSeed,
			cases: []indexError{
				{"class_before_direction", `brin(n,s int4_minmax_ops DESC)`, "42804", `operator class "int4_minmax_ops" does not accept data type text`, ""},
				{"null_placement", `brin(n,s NULLS LAST)`, "0A000", `access method "brin" does not support NULLS FIRST/LAST options`, ""},
			},
		},
	} {
		t.Run(group.method, func(t *testing.T) {
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				group.seed(run)
				for i, tc := range group.cases {
					t.Run(tc.name, func(t *testing.T) {
						q := "CREATE INDEX mc_bad ON " + group.table + " USING " + tc.definition
						if i == 0 {
							q = "/*é*/ " + q
						}
						d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
						d.Hint = tc.hint
						ginUtilityError(t, p, b, conn, q, d)
						multicolumnIndexAbsent(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }, group.table, "mc_bad")
					})
				}
				run(fixture.Exec("CREATE INDEX mc_bad ON "+group.table+" USING "+group.definition, 0))
				run(fixture.Exec("DROP INDEX mc_bad", 0))
				if group.method == "gist" {
					t.Run("exclusion", func(t *testing.T) { multicolumnGiSTExclusion(t, p, b, conn) })
				}
			})
		})
	}

	t.Run("scalar_operator", func(t *testing.T) {
		classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
			_, run := classConn(t, p, b)
			brinIndexSeed(run)
			run(fixture.Exec("CREATE INDEX mc_brin_i ON t USING "+multicolumnBRINDefinition, 0))
			for _, tc := range []struct {
				prefix   string
				position int
			}{{"", 37}, {"/*é*/ ", 43}} {
				q := tc.prefix + `SELECT id FROM t WHERE n >= 4 AND s <-> 'd'::text ORDER BY id`
				d := fixture.ControlsReferenceDiagnostic("42883", "operator does not exist: text <-> text")
				d.Hint = compoundOperatorHint
				d.Position = fixture.Position(tc.position)
				s := fixture.ErrorDiagnostic(q, d)
				s.SelectRows, s.ErrorStage = true, "execute"
				run(s)
				s.Prepared, s.ErrorStage = true, "prepare"
				run(s)
			}
		})
	})
}

func multicolumnIndexAbsent(run func(fixture.Step), table, name string) {
	run(fixture.Select("SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname=$1", []string{"relname"}, []string{"NAME"}, nil, name))
	run(amCount("SELECT count(*) FROM pg_index WHERE indrelid=$1::regclass", 0, table))
	run(ginIDs("SELECT id FROM "+table+" ORDER BY id", []int64{1, 2, 3, 4, 5, 6}))
}

func multicolumnGiSTExclusion(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	const alter = "ALTER TABLE mc_gist ADD CONSTRAINT mc_ex EXCLUDE USING gist"
	missing := fixture.ControlsReferenceDiagnostic("42883", "operator does not exist: point = point")
	missing.Hint = compoundOperatorHint
	nonmember := fixture.ControlsReferenceDiagnostic("42809", `operator <->(point,point) is not a member of operator family "point_ops"`)
	nonmember.Detail = "The exclusion operator must be related to the index operator class for the constraint."
	wrongClass := fixture.ControlsReferenceDiagnostic("42804", multicolumnGiSTWrongClass)
	missingExpression := fixture.ControlsReferenceDiagnostic("42703", `column "missing" does not exist`)
	missingExpression.Position = fixture.Position(71)
	for _, tc := range []struct {
		name, keys string
		want       fixture.Diagnostic
	}{
		{"missing_operator", `(r WITH &&,p WITH =)`, missing},
		{"nonmember", `(r WITH &&,p WITH <->)`, nonmember},
		{"operator_before_direction", `(r WITH &&,p DESC WITH <->)`, nonmember},
		{"first_operator_before_later_class", `(p WITH <->,r missing_ops WITH &&)`, nonmember},
		{"class_before_operator", `(r WITH &&,p range_ops WITH =)`, wrongClass},
		{"later_expression_transform_before_first_operator", `(p WITH =,(missing) WITH &&)`, missingExpression},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ginUtilityError(t, p, b, conn, alter+tc.keys, tc.want)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
			multicolumnIndexAbsent(run, "mc_gist", "mc_ex")
			run(amCount("SELECT count(*) FROM pg_constraint WHERE conrelid='mc_gist'::regclass AND conname='mc_ex'", 0))
		})
	}

	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
	run(fixture.Exec(alter+`(r WITH &&,p WITH ~=)`, 0))
	run(fixture.Exec(`INSERT INTO mc_gist VALUES(7,'[2,4)','(9,8)','[7,9)')`, 1))
	s := fixture.ErrorDiagnostic(`INSERT INTO mc_gist VALUES(8,'[2,4)','(0,0)','[7,9)')`, fixture.ExclusionReferenceConflict("mc_gist", "mc_ex", "r, p", "[2,4), (0,0)", "[1,3), (0,0)"))
	s.ErrorStage = "execute"
	classRoutes(t, p, b, conn, s)
	run(ginIDs("SELECT id FROM mc_gist ORDER BY id", []int64{1, 2, 3, 4, 5, 6, 7}))
}
