package reference_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceIntarrayGiSTDiagnostics(t *testing.T) {
	intarrayGiSTScenario(t, func(t *testing.T, r intarrayGiSTRef) {
		t.Run("class_admission_and_options", func(t *testing.T) { intarrayGiSTOptionFailures(t, r) })
		t.Run("option_token_and_inquiry", func(t *testing.T) { intarrayGiSTOptionTokens(t, r) })
		t.Run("alter_type_leaf_admission", func(t *testing.T) { intarrayGiSTAlterType(t, r) })
		for _, class := range intarrayGiSTClasses {
			t.Run(class.name, func(t *testing.T) {
				key := class.class + "(" + class.option + "=1)"
				rangeClass := class.name == "range"
				t.Run("build", func(t *testing.T) { intarrayGiSTBuildFailures(t, r, class.name, key, rangeClass) })
				t.Run("statement_atomicity", func(t *testing.T) { intarrayGiSTAtomicity(t, r, class.name, key, rangeClass) })
				t.Run("probe_nulls", func(t *testing.T) { intarrayGiSTProbeNulls(t, r, class.name, key) })
			})
		}
		t.Run("key_bounds", func(t *testing.T) { intarrayGiSTKeyBounds(t, r) })
		t.Run("partial_expression_keys", func(t *testing.T) { intarrayGiSTPartialExpression(t, r) })
	})
}

func (r intarrayGiSTRef) failed(t *testing.T, q string, d fixture.Diagnostic, args ...any) {
	t.Helper()
	s := fixture.ErrorDiagnostic(q, d, args...)
	s.ErrorStage = "execute"
	r.both(t, s)
}

func intarrayGiSTNullElement() fixture.Diagnostic {
	return fixture.ControlsReferenceDiagnostic("22004", "array must not contain nulls")
}

func intarrayGiSTTooBig(maximum, current int) fixture.Diagnostic {
	return fixture.ControlsReferenceDiagnostic("54000", fmt.Sprintf("input array is too big (%d maximum allowed, %d current), use gist__intbig_ops opclass instead", maximum, current))
}

func intarrayGiSTIndexAbsent(t *testing.T, r intarrayGiSTRef, table, index string) {
	t.Helper()
	r.run(t, fixture.Select(`SELECT c.relname FROM pg_catalog.pg_class AS c JOIN pg_catalog.pg_namespace AS n ON n.oid=c.relnamespace
		WHERE n.nspname='ia_provider' AND c.relname=`+fixture.ArrayReferenceQuote(index), []string{"relname"}, []string{"NAME"}, nil))
	q := "SELECT count(*) AS indexes FROM pg_catalog.pg_index WHERE indrelid=" + fixture.ArrayReferenceQuote("ia_provider."+table) + "::regclass::oid"
	r.run(t, fixture.Select(q, []string{"indexes"}, []string{"INT8"}, [][]any{{int64(0)}}))
}

func intarrayGiSTOptionFailures(t *testing.T, r intarrayGiSTRef) {
	t.Helper()
	const table, index = "gist_diag_options", "gist_diag_options_i"
	const create = "CREATE INDEX " + index + " ON ia_provider." + table + " USING gist"
	const drop = "DROP INDEX ia_provider." + index
	r.run(t, fixture.Exec("CREATE TABLE ia_provider."+table+"(id integer NOT NULL,a integer[])", 0))
	r.run(t, fixture.Exec("INSERT INTO ia_provider."+table+" VALUES (1,'{2}')", 1))

	missing := fixture.ControlsReferenceDiagnostic("42704", `data type integer[] has no default operator class for access method "gist"`)
	missing.Hint = "You must specify an operator class for the index or define a default operator class for the data type."
	for _, prepared := range []bool{false, true} {
		s := fixture.ErrorDiagnostic(create+"(a)", missing)
		s.Prepared, s.ErrorStage = prepared, "execute"
		r.run(t, s)
		intarrayGiSTIndexAbsent(t, r, table, index)
	}
	r.run(t, fixture.Exec(intarrayGiSTInstall, 0))
	r.run(t, fixture.Exec(create+"(a)", 0))
	r.run(t, fixture.Exec(drop, 0))

	reject := func(t *testing.T, suffix string, want fixture.Diagnostic, good string) {
		t.Helper()
		for _, prepared := range []bool{false, true} {
			s := fixture.ErrorDiagnostic(create+suffix, want)
			s.Prepared, s.ErrorStage = prepared, "execute"
			r.run(t, s)
			intarrayGiSTIndexAbsent(t, r, table, index)
			retry := fixture.Exec(create+good, 0)
			retry.Prepared = prepared
			r.run(t, retry)
			r.run(t, fixture.Exec(drop, 0))
		}
	}
	for _, tc := range []struct{ name, suffix, code, message string }{
		{"invisible", "(a gist__intbig_ops)", "42704", `operator class "gist__intbig_ops" does not exist for access method "gist"`},
		{"wrong_type", "(id " + intarrayGiSTBig + ")", "42804", `operator class "ia_provider.gist__intbig_ops" does not accept data type integer`},
		{"relation_option", "(a) WITH (numranges=1)", "22023", `unrecognized parameter "numranges"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reject(t, tc.suffix, fixture.ControlsReferenceDiagnostic(tc.code, tc.message), "(a "+intarrayGiSTBig+"(siglen=1))")
		})
	}
	for _, tc := range []struct {
		class, option, cross string
		max                  int
	}{
		{intarrayGiSTRange, "numranges", "siglen", 252},
		{intarrayGiSTBig, "siglen", "numranges", 2024},
	} {
		t.Run(tc.option, func(t *testing.T) {
			suffix := func(opt string) string { return "(a " + tc.class + "(" + opt + "))" }
			good := suffix(tc.option + "=1")
			for _, n := range []int{0, tc.max + 1} {
				d := fixture.ControlsReferenceDiagnostic("22023", fmt.Sprintf("value %d out of bounds for option %q", n, tc.option))
				d.Detail = fmt.Sprintf(`Valid values are between "1" and "%d".`, tc.max)
				reject(t, suffix(tc.option+"="+strconv.Itoa(n)), d, good)
			}
			for _, value := range []string{"abc", "true"} {
				d := fixture.ControlsReferenceDiagnostic("22023", fmt.Sprintf("invalid value for integer option %q: %s", tc.option, value))
				reject(t, suffix(tc.option+"="+fixture.ArrayReferenceQuote(value)), d, good)
			}
			d := fixture.ControlsReferenceDiagnostic("22023", fmt.Sprintf("parameter %q specified more than once", tc.option))
			reject(t, suffix(tc.option+"=1,"+tc.option+"=2"), d, good)
			for _, wrong := range []string{tc.cross, "unknown"} {
				d := fixture.ControlsReferenceDiagnostic("22023", fmt.Sprintf("unrecognized parameter %q", wrong))
				reject(t, suffix(wrong+"=1"), d, good)
			}
			badName := fixture.ControlsReferenceDiagnostic("22023", `invalid option name "bad=name": must not contain "="`)
			for _, first := range []string{"unknown=1", tc.option + "='abc'", tc.option + "=1," + tc.option + "=2"} {
				reject(t, suffix(first+`,"bad=name"=1`), badName, good)
			}
		})
	}
}

func intarrayGiSTOptionTokens(t *testing.T, r intarrayGiSTRef) {
	t.Helper()
	const table, index = "ia_provider.gist_diag_tokens", "gist_diag_tokens_i"
	const create = "CREATE INDEX " + index + " ON " + table + " USING gist"
	const drop = "DROP INDEX ia_provider." + index
	const oid = "'ia_provider." + index + "'::regclass::oid"
	const definition = "SELECT pg_get_indexdef(" + oid + ") AS definition"
	r.run(t, fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,a integer[])", 0))
	r.run(t, fixture.Exec("INSERT INTO "+table+" VALUES (1,"+fixture.ArrayReferenceQuote(intarrayGiSTDistinct(16))+")", 1))
	for _, prepared := range []bool{false, true} {
		for _, tc := range []struct{ token, stored string }{
			{"0010", "10"},
			{"0x10", "16"},
			{"+0032", "32"},
		} {
			s := fixture.Exec(create+"(a "+intarrayGiSTRange+"(numranges="+tc.token+"))", 0)
			s.Prepared = prepared
			r.run(t, s)
			r.both(t, fixture.Select("SELECT attoptions::text AS options FROM pg_catalog.pg_attribute WHERE attrelid="+oid+" AND attnum=1",
				[]string{"options"}, []string{"TEXT"}, [][]any{{"{numranges=" + tc.stored + "}"}}))
			r.both(t, fixture.Select(definition, []string{"definition"}, []string{"TEXT"},
				[][]any{{create + " (a " + intarrayGiSTRange + " (numranges='" + tc.stored + "'))"}}))
			if tc.token == "0010" && !prepared {
				r.run(t, fixture.Exec("SET quote_all_identifiers TO on", 0))
				r.both(t, fixture.Select(definition, []string{"definition"}, []string{"TEXT"},
					[][]any{{`CREATE INDEX "gist_diag_tokens_i" ON "ia_provider"."gist_diag_tokens" USING "gist" ("a" "ia_provider"."gist__int_ops" ("numranges"='10'))`}}))
				if !r.b.PG {
					dump := fixture.ExtensionDump(t, r.p.Ctx, r.p.Native)
					if !strings.Contains(dump, `(numranges='10')`) || strings.Contains(dump, `("numranges"=`) {
						t.Fatal("Dump did not retain the canonical unquoted option name")
					}
				}
				r.run(t, fixture.Exec("RESET quote_all_identifiers", 0))
			}
			r.run(t, fixture.Exec(drop, 0))
		}
	}

	// Strings still pass their literal text to the callback; 0010 is octal
	// there, so a key with 16 distinct values exceeds the limit of 15.
	r.failed(t, create+"(a "+intarrayGiSTRange+"(numranges='0010'))", intarrayGiSTTooBig(15, 16))
	bounds := fixture.ControlsReferenceDiagnostic("22023", `value 2025 out of bounds for option "siglen"`)
	bounds.Detail = `Valid values are between "1" and "2024".`
	r.failed(t, create+"(a "+intarrayGiSTBig+"(siglen=02025))", bounds)
	r.run(t, fixture.Exec("DELETE FROM "+table+" WHERE id=1", 1))
	r.run(t, fixture.Exec(create+"(a "+intarrayGiSTRange+"(numranges='0010'))", 0))
	r.both(t, fixture.Select("SELECT attoptions::text AS options FROM pg_catalog.pg_attribute WHERE attrelid="+oid+" AND attnum=1",
		[]string{"options"}, []string{"TEXT"}, [][]any{{"{numranges=0010}"}}))
	r.both(t, fixture.Select(definition, []string{"definition"}, []string{"TEXT"},
		[][]any{{create + " (a " + intarrayGiSTRange + " (numranges='0010'))"}}))
}

func intarrayGiSTAlterType(t *testing.T, r intarrayGiSTRef) {
	t.Helper()
	for _, tc := range []struct{ name, key string }{
		{"plain", "a"},
		{"derived", "(COALESCE(a,a))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := "ia_provider.gist_diag_alter_" + tc.name
			index := "gist_diag_alter_" + tc.name + "_i"
			r.run(t, fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,a point)", 0))
			r.run(t, fixture.Exec("INSERT INTO "+table+" VALUES (1,'(1,1)')", 1))
			r.run(t, fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist("+tc.key+")", 0))
			r.run(t, fixture.Exec("ALTER TABLE "+table+" ALTER COLUMN a TYPE integer[] USING ARRAY[1]", 0))
			r.both(t, fixture.Select(`SELECT c.opcname FROM pg_catalog.pg_index i JOIN pg_catalog.pg_opclass c ON c.oid=i.indclass[0]
				WHERE i.indexrelid='ia_provider.`+index+`'::regclass::oid`, []string{"opcname"}, []string{"NAME"}, [][]any{{"gist__int_ops"}}))
			tx, err := r.c.BeginTx(r.p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			run := func(s fixture.Step) { fixture.RunStep(t, r.p.Ctx, tx, r.b.Recorder, s) }
			for _, prepared := range []bool{false, true} {
				run(fixture.Exec("SAVEPOINT checked_leaf", 0))
				bad := fixture.ErrorDiagnostic("INSERT INTO "+table+" VALUES (2,$1::integer[]) RETURNING id,a", intarrayGiSTNullElement(), "{NULL}")
				bad.Prepared, bad.SelectRows, bad.ErrorStage = prepared, true, "execute"
				run(bad)
				run(fixture.Exec("ROLLBACK TO SAVEPOINT checked_leaf", 0))
				run(fixture.Exec("RELEASE SAVEPOINT checked_leaf", 0))
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			r.both(t, r.arrayRows("SELECT id,a FROM "+table+" ORDER BY id", [][]any{{int64(1), "{1}"}}))
		})
	}
}

func intarrayGiSTBuildFailures(t *testing.T, r intarrayGiSTRef, name, key string, rangeClass bool) {
	t.Helper()
	table := "gist_diag_build_" + name
	index := table + "_i"
	qualified := "ia_provider." + table
	create := "CREATE INDEX " + index + " ON " + qualified + " USING gist(a " + key + ")"
	read := "SELECT id,a FROM " + qualified + " ORDER BY id"
	r.run(t, fixture.Exec("CREATE TABLE "+qualified+"(id integer NOT NULL,a integer[])", 0))
	r.run(t, fixture.Exec("INSERT INTO "+qualified+" VALUES (1,'{1,1,1}')", 1))
	cases := []struct {
		input string
		want  fixture.Diagnostic
	}{{"{NULL}", intarrayGiSTNullElement()}}
	if rangeClass {
		cases = append(cases, struct {
			input string
			want  fixture.Diagnostic
		}{"{1,2}", intarrayGiSTTooBig(1, 2)})
	}
	for _, tc := range cases {
		r.run(t, fixture.Exec("INSERT INTO "+qualified+" VALUES (2,$1::integer[])", 1, tc.input))
		original := r.arrayRows(read, [][]any{{int64(1), "{1,1,1}"}, {int64(2), tc.input}})
		for _, prepared := range []bool{false, true} {
			bad := fixture.ErrorDiagnostic(create, tc.want)
			bad.Prepared, bad.ErrorStage = prepared, "execute"
			r.run(t, bad)
			intarrayGiSTIndexAbsent(t, r, table, index)
			r.run(t, original)
		}
		r.run(t, fixture.Exec("DELETE FROM "+qualified+" WHERE id=2", 1))
		r.run(t, fixture.Prepared(fixture.Exec(create, 0)))
		r.both(t, r.arrayRows(read, [][]any{{int64(1), "{1,1,1}"}}))
		r.run(t, fixture.Exec("DROP INDEX ia_provider."+index, 0))
	}
}

func intarrayGiSTAtomicity(t *testing.T, r intarrayGiSTRef, name, key string, rangeClass bool) {
	t.Helper()
	table := "ia_provider.gist_diag_atomic_" + name
	index := "gist_diag_atomic_" + name + "_i"
	read := "SELECT id,a FROM " + table + " ORDER BY id"
	insert := "INSERT INTO " + table + " VALUES (3,$1::integer[]),(4,$2::integer[])"
	update := "UPDATE " + table + " SET a=CASE WHEN id=1 THEN $1::integer[] ELSE $2::integer[] END WHERE id<=2"
	r.run(t, fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,a integer[])", 0))
	r.run(t, fixture.Exec("INSERT INTO "+table+" VALUES (1,'{1,1,1}'),(2,'{2}')", 2))
	r.run(t, fixture.Exec("CREATE INDEX "+index+" ON "+table+" USING gist(a "+key+")", 0))
	originalRows := [][]any{{int64(1), "{1,1,1}"}, {int64(2), "{2}"}}
	original := r.arrayRows(read, originalRows)
	cases := []struct {
		input string
		want  fixture.Diagnostic
	}{{"{2,NULL,1,3,2}", intarrayGiSTNullElement()}}
	if rangeClass {
		cases = append(cases, struct {
			input string
			want  fixture.Diagnostic
		}{"{2,1,3,2}", intarrayGiSTTooBig(1, 3)})
	}
	for _, tc := range cases {
		for _, operation := range []string{insert, update} {
			for _, prepared := range []bool{false, true} {
				bad := fixture.ErrorDiagnostic(operation, tc.want, "{3,3}", tc.input)
				bad.Prepared, bad.ErrorStage = prepared, "execute"
				r.run(t, bad)
				r.both(t, original)
			}
		}
	}

	// Use Exec for multirow RETURNING: PostgreSQL's streaming driver can
	// otherwise expose a DataRow before receiving the later key error.
	r.failed(t, insert+" RETURNING id,a", intarrayGiSTNullElement(), "{3}", "{NULL}")
	returning := fixture.ErrorDiagnostic("INSERT INTO "+table+" VALUES (3,$1::integer[]) RETURNING id,a", intarrayGiSTNullElement(), "{NULL}")
	returning.SelectRows, returning.ErrorStage = true, "execute"
	r.both(t, returning)
	r.both(t, original)
	// Retry the identical prepared shapes with exactly one distinct member.
	r.run(t, fixture.Prepared(fixture.Exec(insert, 2, "{}", nil)))
	r.run(t, fixture.Prepared(fixture.Exec(update, 2, "{3,3}", "{4}")))
	committed := [][]any{{int64(1), "{3,3}"}, {int64(2), "{4}"}, {int64(3), "{}"}, {int64(4), nil}}
	r.both(t, r.arrayRows(read, committed))

	tx, err := r.c.BeginTx(r.p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	run := func(s fixture.Step) { fixture.RunStep(t, r.p.Ctx, tx, r.b.Recorder, s) }
	run(fixture.Prepared(fixture.Exec("INSERT INTO "+table+" VALUES (5,$1::integer[])", 1, "{5,5}")))
	run(fixture.Exec("SAVEPOINT key_check", 0))
	s := fixture.ErrorDiagnostic(update, intarrayGiSTNullElement(), "{8}", "{NULL}")
	s.ErrorStage = "execute"
	run(fixture.Prepared(s))
	run(fixture.Exec("ROLLBACK TO SAVEPOINT key_check", 0))
	run(r.arrayRows(read, append(committed, []any{int64(5), "{5,5}"})))
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	r.both(t, r.arrayRows(read, committed))
}

func intarrayGiSTDistinct(count int) string {
	var b strings.Builder
	b.WriteByte('{')
	for i := 1; i <= count; i++ {
		if i != 1 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(i))
	}
	b.WriteByte('}')
	return b.String()
}

func intarrayGiSTKeyBounds(t *testing.T, r intarrayGiSTRef) {
	t.Helper()
	for _, tc := range []struct {
		name, class    string
		accepted, next int
		rejectNext     bool
	}{
		{"default", "", 199, 200, true},
		{"range_max", " " + intarrayGiSTRange + "(numranges=252)", 503, 504, true},
		{"signature_min", " " + intarrayGiSTBig + "(siglen=1)", 200, 504, false},
		{"signature_max", " " + intarrayGiSTBig + "(siglen=2024)", 200, 504, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := "gist_diag_bound_" + tc.name
			table := "ia_provider." + name
			read := "SELECT id,a FROM " + table + " ORDER BY id"
			r.run(t, fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,a integer[])", 0))
			first, next := intarrayGiSTDistinct(tc.accepted), intarrayGiSTDistinct(tc.next)
			r.run(t, fixture.Prepared(fixture.Exec("INSERT INTO "+table+" VALUES (1,$1::integer[])", 1, first)))
			r.run(t, fixture.Exec("CREATE INDEX "+name+"_i ON "+table+" USING gist(a"+tc.class+")", 0))
			original := r.arrayRows(read, [][]any{{int64(1), first}})
			r.both(t, original)
			if tc.rejectNext {
				r.failed(t, "INSERT INTO "+table+" VALUES (2,$1::integer[])", intarrayGiSTTooBig(tc.accepted, tc.next), next)
				r.both(t, original)
			} else {
				r.run(t, fixture.Prepared(fixture.Exec("UPDATE "+table+" SET a=$1::integer[] WHERE id=1", 1, next)))
				r.both(t, r.arrayRows(read, [][]any{{int64(1), next}}))
			}
		})
	}
}

func intarrayGiSTPartialExpression(t *testing.T, r intarrayGiSTRef) {
	t.Helper()
	const table = "ia_provider.gist_diag_expression"
	const read = "SELECT id,a FROM " + table + " ORDER BY id"
	r.run(t, fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,a integer[],active boolean NOT NULL)", 0))
	r.run(t, fixture.Exec("INSERT INTO "+table+" VALUES (1,'{NULL}',false),(2,NULL,true)", 2))
	// Index the result of an expression, not column a. NULL elements of a
	// are irrelevant until the row qualifies or the expression actually emits them.
	r.run(t, fixture.Exec("CREATE INDEX gist_diag_expression_i ON "+table+" USING gist ((COALESCE(a,ARRAY[1])) "+intarrayGiSTRange+"(numranges=1)) WHERE active", 0))
	const promote = "UPDATE " + table + " SET active=true WHERE id=1"
	const change = "UPDATE " + table + " SET a=$1::integer[] WHERE id=2"
	r.failed(t, promote, intarrayGiSTNullElement())
	r.failed(t, change, intarrayGiSTTooBig(1, 2), "{1,2}")
	active := "SELECT id,a FROM " + table + " WHERE active ORDER BY id"
	r.both(t, r.arrayRows(active, [][]any{{int64(2), nil}}))
	r.run(t, fixture.Exec("INSERT INTO "+table+" VALUES (3,'{2,NULL}',false)", 1))
	r.both(t, r.arrayRows(read, [][]any{{int64(1), "{NULL}"}, {int64(2), nil}, {int64(3), "{2,NULL}"}}))
	r.run(t, fixture.Prepared(fixture.Exec(change, 1, "{1,1}")))
	r.both(t, r.arrayRows(read, [][]any{{int64(1), "{NULL}"}, {int64(2), "{1,1}"}, {int64(3), "{2,NULL}"}}))
}

func intarrayGiSTProbeNulls(t *testing.T, r intarrayGiSTRef, name, key string) {
	t.Helper()
	table := "gist_diag_probe_" + name
	index := table + "_i"
	qualified := "ia_provider." + table
	create := "CREATE INDEX " + index + " ON " + qualified + " USING gist(a " + key + ")"
	r.run(t, fixture.Exec("CREATE TABLE "+qualified+"(id integer NOT NULL,a integer[])", 0))
	r.run(t, fixture.Exec("INSERT INTO "+qualified+" VALUES (1,'{2}'),(2,NULL)", 2))
	r.run(t, fixture.Exec(create, 0))
	overlap := intarrayGiSTPredicate{"ia_provider", "&&", "integer[]", "{NULL}", false}
	predicates := []intarrayGiSTPredicate{
		overlap,
		{"ia_provider", "@>", "integer[]", "{NULL}", false},
		{"pg_catalog", "=", "integer[]", "{NULL}", false},
	}
	for _, indexed := range []bool{false, true} {
		intarrayGiSTMethods(t, r, r.c, "SET ", indexed)
		for _, pred := range predicates {
			literal := pred.selectSQL(table, fixture.ArrayReferenceQuote(pred.value))
			parameter := pred.selectSQL(table, "$1")
			if r.b.PG {
				intarrayGiSTExplain(t, r, r.c, literal, table, index, pred, indexed)
			}
			held := r.hold(t, parameter)
			for _, value := range []any{nil, pred.value, nil} {
				if value == nil || (!indexed && pred.operator == "=") {
					s := r.arrayRows(parameter, nil, value)
					r.both(t, s)
					fixture.RunStep(t, r.p.Ctx, held, r.b.Recorder, s)
					continue
				}
				s := fixture.ErrorDiagnostic(parameter, intarrayGiSTNullElement(), value)
				s.SelectRows, s.ErrorStage = true, "execute"
				r.both(t, s)
				fixture.RunStep(t, r.p.Ctx, held, r.b.Recorder, s)
			}
			if !indexed && pred.operator == "=" {
				r.both(t, r.arrayRows(literal, nil))
			} else {
				s := fixture.ErrorDiagnostic(literal, intarrayGiSTNullElement())
				s.SelectRows, s.ErrorStage = true, "execute"
				r.both(t, s)
			}
			intarrayGiSTProjection(t, r, table, pred, 1, nil, nil)
		}
	}

	// Build a fresh index whose only leaf is SQL NULL: dead heap versions
	// from deleting the non-NULL key above could still demand consistent().
	control := table + "_only_null"
	qualified = "ia_provider." + control
	r.run(t, fixture.Exec("CREATE TABLE "+qualified+"(id integer NOT NULL,a integer[])", 0))
	r.run(t, fixture.Exec("INSERT INTO "+qualified+" VALUES (1,NULL)", 1))
	r.run(t, fixture.Exec("CREATE INDEX "+control+"_i ON "+qualified+" USING gist(a "+key+")", 0))
	for _, pred := range predicates {
		literal := pred.selectSQL(control, fixture.ArrayReferenceQuote(pred.value))
		if r.b.PG {
			intarrayGiSTExplain(t, r, r.c, literal, control, control+"_i", pred, true)
		}
		r.both(t, r.arrayRows(literal, nil))
		r.both(t, r.arrayRows(pred.selectSQL(control, "$1"), nil, pred.value))
	}
	for _, setting := range []string{"enable_seqscan", "enable_indexscan", "enable_indexonlyscan", "enable_bitmapscan"} {
		r.run(t, fixture.Exec("RESET "+setting, 0))
	}
}
