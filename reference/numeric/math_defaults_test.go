package reference_test

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceMathColumnDefaults(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }

			// Minimal repro from ent/ent (zoos table with floor(random() * ~(1<<31))).
			run(fixture.Exec(
				"CREATE TABLE zoos (id bigint NOT NULL DEFAULT (floor(random() * ~(1<<31))), PRIMARY KEY (id))",
				0,
			))
			insertRepro := fixture.Select(
				"INSERT INTO zoos DEFAULT VALUES RETURNING id IS NOT NULL",
				[]string{"?column?"},
				[]string{"BOOL"},
				[][]any{{true}},
			)
			run(insertRepro)
			run(fixture.Prepared(insertRepro))

			// Verify returned id is a valid non-NULL bigint via direct and prepared paths.
			for _, prepared := range []bool{false, true} {
				var id int64
				if prepared {
					stmt, err := c.PrepareContext(p.Ctx, "INSERT INTO zoos DEFAULT VALUES RETURNING id")
					if err != nil {
						t.Fatal(err)
					}
					err = stmt.QueryRowContext(p.Ctx).Scan(&id)
					closeErr := stmt.Close()
					if err != nil {
						t.Fatal(err)
					}
					if closeErr != nil {
						t.Fatal(closeErr)
					}
				} else {
					if err := c.QueryRowContext(p.Ctx, "INSERT INTO zoos DEFAULT VALUES RETURNING id").Scan(&id); err != nil {
						t.Fatal(err)
					}
				}
			}

			// Inspect zoos.id column_default respecting the DEPARSE-IMPLICIT-CAST boundary:
			// verify the floor((random() * ...)) call structure and bitwise operand.
			var zoosDefault string
			if err := c.QueryRowContext(
				p.Ctx,
				"SELECT column_default FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'zoos' AND column_name = 'id'",
			).Scan(&zoosDefault); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(zoosDefault, "floor((random() * ") || !strings.Contains(zoosDefault, "~ (1 << 31)") {
				t.Fatalf("unexpected zoos.id column_default: %q", zoosDefault)
			}

			// Representative scalar mathNames in column DEFAULT expressions
			// (direct, omitted-column INSERT, and prepared paths).
			run(fixture.Exec(
				`CREATE TABLE math_defaults (
					tag text NOT NULL DEFAULT 'default',
					c_abs integer NOT NULL DEFAULT abs(-7),
					c_ceil numeric NOT NULL DEFAULT ceil(1.2),
					c_ceiling numeric NOT NULL DEFAULT ceiling(1.2),
					c_round numeric NOT NULL DEFAULT round(2.6),
					c_trunc numeric NOT NULL DEFAULT trunc(2.9),
					c_mod integer NOT NULL DEFAULT mod(17, 5),
					c_div numeric NOT NULL DEFAULT div(17.0, 5.0),
					c_exp numeric NOT NULL DEFAULT exp(0.0),
					c_sqrt numeric NOT NULL DEFAULT sqrt(9.0),
					c_pi double precision NOT NULL DEFAULT pi()
				)`,
				0,
			))

			wantCols := []string{"tag", "c_abs", "c_ceil", "c_ceiling", "c_round", "c_trunc", "c_mod", "c_div", "c_exp", "c_sqrt", "c_pi"}
			wantTypes := []string{"TEXT", "INT4", "NUMERIC", "NUMERIC", "NUMERIC", "NUMERIC", "INT4", "NUMERIC", "NUMERIC", "NUMERIC", "FLOAT8"}
			wantRow := func(tag string) [][]any {
				return [][]any{{tag, int64(7), "2", "2", "3", "2", int64(2), "3", "1.0000000000000000", "3.000000000000000", math.Pi}}
			}

			defaultValuesStep := fixture.Select(
				"INSERT INTO math_defaults DEFAULT VALUES RETURNING tag, c_abs, c_ceil, c_ceiling, c_round, c_trunc, c_mod, c_div, c_exp, c_sqrt, c_pi",
				wantCols, wantTypes, wantRow("default"),
			)
			run(defaultValuesStep)
			run(fixture.Prepared(defaultValuesStep))

			omittedColStep := fixture.Select(
				"INSERT INTO math_defaults (tag) VALUES ($1) RETURNING tag, c_abs, c_ceil, c_ceiling, c_round, c_trunc, c_mod, c_div, c_exp, c_sqrt, c_pi",
				wantCols, wantTypes, wantRow("omitted"),
				"omitted",
			)
			run(omittedColStep)
			run(fixture.Prepared(omittedColStep))

			// Exact column_default / pg_get_expr checks on expressions without binary implicit casts.
			run(fixture.Select(
				`SELECT column_name, column_default
				 FROM information_schema.columns
				 WHERE table_schema = 'public' AND table_name = 'math_defaults' AND column_name <> 'tag'
				 ORDER BY ordinal_position`,
				[]string{"column_name", "column_default"},
				[]string{"NAME", "VARCHAR"},
				[][]any{
					{"c_abs", "abs('-7'::integer)"},
					{"c_ceil", "ceil(1.2)"},
					{"c_ceiling", "ceiling(1.2)"},
					{"c_round", "round(2.6)"},
					{"c_trunc", "trunc(2.9)"},
					{"c_mod", "mod(17, 5)"},
					{"c_div", "div(17.0, 5.0)"},
					{"c_exp", "exp(0.0)"},
					{"c_sqrt", "sqrt(9.0)"},
					{"c_pi", "pi()"},
				},
			))

			run(fixture.Select(
				`SELECT a.attname, pg_get_expr(d.adbin, d.adrelid) AS expr
				 FROM pg_attrdef d
				 JOIN pg_attribute a ON a.attrelid = d.adrelid AND a.attnum = d.adnum
				 WHERE d.adrelid = 'math_defaults'::regclass AND a.attname IN ('c_abs', 'c_round', 'c_pi')
				 ORDER BY a.attnum`,
				[]string{"attname", "expr"},
				[]string{"NAME", "TEXT"},
				[][]any{
					{"c_abs", "abs('-7'::integer)"},
					{"c_round", "round(2.6)"},
					{"c_pi", "pi()"},
				},
			))
		})
	}

	// Native-only Dump/Reset/Restore round-trip for math DEFAULT expressions.
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal(err)
	}
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal(err)
	}
	if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	var redump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &redump); err != nil {
		t.Fatal(err)
	}
	if redump.String() != dump.String() {
		t.Fatalf("non-deterministic dump after restore")
	}

	var restoredOK bool
	if err := p.Native.QueryRowContext(p.Ctx, "INSERT INTO zoos DEFAULT VALUES RETURNING id IS NOT NULL").Scan(&restoredOK); err != nil || !restoredOK {
		t.Fatalf("post-restore zoos insert: ok=%v err=%v", restoredOK, err)
	}
	var cAbs int64
	var cPi float64
	if err := p.Native.QueryRowContext(p.Ctx, "INSERT INTO math_defaults (tag) VALUES ('restored') RETURNING c_abs, c_pi").Scan(&cAbs, &cPi); err != nil || cAbs != 7 || cPi != math.Pi {
		t.Fatalf("post-restore math_defaults insert: c_abs=%d c_pi=%v err=%v", cAbs, cPi, err)
	}
}
