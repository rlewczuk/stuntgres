package parser

import (
	"testing"

	"stuntgres/internal/sqlstate"
)

func TestForeignKeyTemporalSyntax(t *testing.T) {
	t.Run("explicit_period", func(t *testing.T) {
		stmts, err := Parse("CREATE TABLE c(id INT, valid_at int4range, CONSTRAINT c_fk FOREIGN KEY(id, PERIOD valid_at) REFERENCES p(id, PERIOD valid_at))")
		if err != nil {
			t.Fatal(err)
		}
		ct := stmts[0].(*CreateTable)
		fk := ct.Elements[2].ForeignKey
		if fk == nil || fk.Name.Text != "c_fk" || !fk.Period || !fk.ReferencedPeriod {
			t.Fatalf("unexpected FK AST: %#v", fk)
		}
		if len(fk.Columns) != 2 || fk.Columns[0].Text != "id" || fk.Columns[1].Text != "valid_at" {
			t.Fatalf("unexpected FK columns: %#v", fk.Columns)
		}
		if len(fk.Referenced) != 2 || fk.Referenced[0].Text != "id" || fk.Referenced[1].Text != "valid_at" {
			t.Fatalf("unexpected FK referenced: %#v", fk.Referenced)
		}
	})

	t.Run("implicit_referenced", func(t *testing.T) {
		stmts, err := Parse("CREATE TABLE c(id INT, valid_at int4range, FOREIGN KEY(id, PERIOD valid_at) REFERENCES p)")
		if err != nil {
			t.Fatal(err)
		}
		ct := stmts[0].(*CreateTable)
		fk := ct.Elements[2].ForeignKey
		if fk == nil || !fk.Period || fk.ReferencedPeriod || len(fk.Referenced) != 0 {
			t.Fatalf("unexpected implicit FK AST: %#v", fk)
		}
	})

	t.Run("syntax_errors", func(t *testing.T) {
		for _, q := range []string{
			"CREATE TABLE c(valid_at int4range, FOREIGN KEY(PERIOD valid_at) REFERENCES p(PERIOD valid_at))",
			"CREATE TABLE c(valid_at int4range REFERENCES p(PERIOD valid_at))",
			"CREATE TABLE c(valid_at int4range REFERENCES p(id, PERIOD valid_at))",
		} {
			_, err := Parse(q)
			if err == nil {
				t.Fatalf("expected 42601 syntax error for %q", q)
			}
			se, ok := err.(*sqlstate.Error)
			if !ok || se.Code != "42601" {
				t.Fatalf("expected 42601 for %q, got %v", q, err)
			}
		}
	})
}
