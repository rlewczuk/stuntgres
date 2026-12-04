package proc

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func TestPLpgSQLQueryLoopValidation(t *testing.T) {
	const source = `<<s>> DECLARE r record; a ALIAS FOR r; BEGIN <<row_scan>> FOR s.a IN SELECT r.a+a.a AS n LOOP r.b:=1; CONTINUE row_scan WHEN false; EXIT row_scan; END LOOP row_scan; CASE 1 WHEN 1 THEN RETURN 7; ELSE RETURN 8; END CASE; END s`
	d := conditionalUnitDefinition(t, source)
	p := d.PL
	body := p.Root.Statements[0].Block
	loop := body.Statements[0].QueryLoop
	if len(p.Variables) != 2 || !loop.WholeRow || len(loop.Targets) != 1 || loop.Targets[0].Slot != body.Bindings["r"] || len(loop.Targets[0].Steps) != 0 || len(loop.Body.Bindings) != 0 || loop.Body.Statements[1].Transfer != loop.Body.Control || loop.Body.Statements[2].Transfer != loop.Body.Control {
		t.Fatal("query loop created a shadow or lost enclosing target/control")
	}
	if got := body.Statements[1].Case.SearchName; got != "__Case__Variable_4__" {
		t.Fatal("query/body original-field ledger", got)
	}
	variables := slices.Clone(p.Variables)
	syntax, err := parser.ParsePLpgSQL(source, parser.PLReturnPolicy{})
	if err != nil || !reflect.DeepEqual(syntax, d.PLSyntax) {
		t.Fatal("compilation mutated syntax", err)
	}
	for _, name := range []string{"slot", "steps", "source", "body", "control", "payload", "span", "missing", "ledger"} {
		t.Run(name, func(t *testing.T) {
			candidate := conditionalUnitDefinition(t, source)
			b := candidate.PL.Root.Statements[0].Block
			in := &b.Statements[0]
			q := in.QueryLoop
			switch name {
			case "slot":
				q.Targets[0].Slot = candidate.PL.FoundSlot
			case "steps":
				q.Targets[0].Steps = []parser.TargetStep{{Field: &parser.Identifier{Text: "a"}}}
			case "source":
				q.Query = &parser.Select{}
			case "body":
				q.Body = b
			case "control":
				q.Body.Statements[2].Transfer = candidate.PL.Root.Control
			case "payload":
				in.Query = &parser.Select{}
			case "span":
				in.Syntax.QueryLoop.End.Character++
			case "missing":
				in.QueryLoop = nil
			case "ledger":
				b.Statements[1].Case.SearchName = "__Case__Variable_3__"
			}
			if err := candidate.PL.ValidateDefinition(candidate); err == nil {
				t.Fatal("accepted forged", name)
			}
			if !reflect.DeepEqual(p.Variables, variables) || !reflect.DeepEqual(d.PLSyntax, syntax) {
				t.Fatal("candidate mutation reached original program")
			}
			if err := p.ValidateDefinition(d); err != nil {
				t.Fatal("original program damaged", err)
			}
		})
	}
	copyProgram := *p
	copyProgram.Variables = slices.Clone(p.Variables)
	if !p.SameLayout(&copyProgram) {
		t.Fatal("immutable usage copy changed layout")
	}
	for _, query := range []string{`SELECT 1 AS i`, `INSERT INTO q VALUES (1) RETURNING i`, `UPDATE q SET i=2 RETURNING i`, `DELETE FROM q RETURNING i`, `WITH c AS (SELECT 1 AS i) SELECT i FROM c`} {
		conditionalUnitDefinition(t, `DECLARE r record; BEGIN FOR r IN `+query+` LOOP END LOOP; RETURN 7; END`)
	}
	t.Run("scalar_list", func(t *testing.T) {
		const source = `<<bb>> DECLARE n integer; a ALIAS FOR n; r record; BEGIN FOR bb.a,r.i,r.j IN SELECT r.i,r.k LOOP r.i:=1; END LOOP; CASE 1 WHEN 1 THEN RETURN n; END CASE; END bb`
		d := conditionalUnitDefinition(t, source)
		block := d.PL.Root.Statements[0].Block
		in := block.Statements[0]
		q := in.QueryLoop
		if q.WholeRow || len(q.Targets) != 3 || len(q.Body.Bindings) != 0 ||
			len(d.PL.Variables) != 3 || q.Targets[0].Slot != block.Bindings["n"] || len(q.Targets[0].Steps) != 0 {
			t.Fatal("scalar list did not bind to existing destinations", q.Targets)
		}
		for i, name := range []string{"i", "j"} {
			target := q.Targets[i+1]
			raw := in.Syntax.QueryLoop.Targets[i+1].(parser.FieldExpr)
			if target.Slot != block.Bindings["r"] || len(target.Steps) != 1 || target.Steps[0].Field == nil ||
				*target.Steps[0].Field != raw.Field || raw.Field.Text != name {
				t.Fatal("checked field identity/order", target, raw)
			}
		}
		if got := block.Statements[1].Case.SearchName; got != "__Case__Variable_7__" {
			t.Fatal("ledger should count three distinct fields and one scalar-list ROW", got)
		}
		for _, name := range []string{"count", "order", "field", "slot", "kind", "comma_count", "comma_position", "target_position", "in_position"} {
			t.Run(name, func(t *testing.T) {
				candidate := conditionalUnitDefinition(t, source)
				block := candidate.PL.Root.Statements[0].Block
				in := &block.Statements[0]
				q, raw := in.QueryLoop, in.Syntax.QueryLoop
				switch name {
				case "count":
					q.Targets = q.Targets[:2]
				case "order":
					q.Targets[1], q.Targets[2] = q.Targets[2], q.Targets[1]
				case "field":
					q.Targets[1].Steps[0].Field = q.Targets[2].Steps[0].Field
				case "slot":
					q.Targets[0].Slot = block.Bindings["r"]
				case "kind":
					q.WholeRow = true
				case "comma_count":
					raw.TargetCommas = raw.TargetCommas[:1]
				case "comma_position":
					raw.TargetCommas[0] = raw.TargetCommas[1]
				case "target_position":
					field := raw.Targets[1].(parser.FieldExpr)
					field.Field.Pos.Character++
					raw.Targets[1] = field
					q.Targets[1].Steps[0].Field = &field.Field
				case "in_position":
					raw.In.Character++
				}
				if err := candidate.PL.ValidateDefinition(candidate); err == nil {
					t.Fatal("accepted forged scalar target", name)
				}
			})
		}
	})
	t.Run("header_positions", func(t *testing.T) {
		const source = `DECLARE x integer; BEGIN
			/* é中 */
			FOR x IN SELECT 1 LOOP
				IF true THEN FOR x IN SELECT 2 LOOP END LOOP;
				ELSE FOR x IN SELECT 3 LOOP END LOOP; END IF;
			END LOOP;
			BEGIN
				FOR x IN SELECT 4 LOOP END LOOP;
			EXCEPTION WHEN OTHERS THEN
				FOR x IN SELECT 5 LOOP END LOOP;
			END;
			/* ß */ FOR x IN SELECT 6 LOOP END LOOP;
			RETURN x;
		END`
		d := walkUnitDefinition(t, source)
		in := d.PL.Root.Statements[0].Block.Statements[2]
		q := in.Syntax.QueryLoop
		// Keep every local character delta and byte offset intact. Only the
		// absolute character position of this later header is wrong.
		in.Syntax.Pos.Character++
		target := q.Targets[0].(parser.ColumnExpr)
		target.Pos.Character++
		target.Name.Parts[0].Pos.Character++
		q.Targets[0] = target
		q.In.Character++
		q.Query.(*parser.Select).Pos.Character++
		q.Start.Character++
		q.End.Character++
		q.Delimiter.Character++
		q.Body.Pos.Character++
		if err := d.PL.ValidateDefinition(d); err == nil {
			t.Fatal("accepted a coherently shifted query FOR header")
		}
	})
	t.Run("header_errors", func(t *testing.T) {
		for _, tc := range []struct {
			targets, anchor, code, message string
		}{
			{"x, Pg_RoUtInE_OiD", "Pg_RoUtInE_OiD", "42601", `syntax error at or near "Pg_RoUtInE_OiD"`},
			{"x,", "iN SELECT", "42601", `syntax error at or near "iN"`},
			{strings.Repeat("x,", 1024), ", iN SELECT", "54000", "too many INTO variables specified"},
		} {
			source := `DECLARE x integer; BEGIN FOR ` + tc.targets + ` iN SELECT 1 LOOP END LOOP; RETURN x; END`
			raw, err := parser.ParsePLpgSQL(source, parser.PLReturnPolicy{})
			if err != nil {
				t.Fatal(err)
			}
			integer := plUnitInteger(t).Usage()
			d := &Definition{Kind: PLpgSQLBody, Name: "incomplete_list", Result: integer, Source: source, PLSyntax: raw}
			program, err := CompilePL(d, raw, false, plUnitCollation(t), plUnitResolver(t, integer))
			var got *sqlstate.Error
			if program != nil || !errors.As(err, &got) || got.Code != tc.code || got.Message != tc.message ||
				got.Position != strconv.Itoa(strings.Index(source, tc.anchor)+1) {
				t.Fatalf("expected %s at %q: got program %p, error %+v", tc.code, tc.anchor, program, err)
			}
		}
	})
	t.Run("forged_incomplete_list", func(t *testing.T) {
		const source = `DECLARE x integer; y integer; BEGIN FOR x, y IN SELECT 1 LOOP END LOOP; RETURN x; END`
		d := conditionalUnitDefinition(t, source)
		in := d.PL.Root.Statements[0].Block.Statements[0]
		q := in.Syntax.QueryLoop
		// Remove the last destination from source, syntax and checked targets
		// without moving any source position of the surviving header.
		d.Source = strings.Replace(source, `x, y IN`, `x,   IN`, 1)
		d.PL.Source = d.Source
		q.TrailingComma = q.TargetCommas[0]
		q.TargetCommas = nil
		q.Targets = q.Targets[:1]
		in.QueryLoop.Targets = in.QueryLoop.Targets[:1]
		if err := d.PL.ValidateDefinition(d); err == nil {
			t.Fatal("accepted a checked program with an incomplete query FOR header")
		}
	})
}
