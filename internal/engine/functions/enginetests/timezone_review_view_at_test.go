package enginetests_test

import (
	"context"
	"database/sql/driver"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
)

func TestTimezoneReviewViewAtCaptured(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	for _, q := range []string{"SET TIME ZONE 'UTC'", "CREATE TABLE tz_at_source(id INT,value TIMESTAMP,zone TEXT)", "INSERT INTO tz_at_source VALUES(1,'2004-07-01 12:00','UTC')", "CREATE VIEW tz_at AS SELECT (value AT TIME ZONE zone AT TIME ZONE 'UTC')::TEXT AS explicit,(value AT LOCAL AT TIME ZONE 'UTC')::TEXT AS local_value FROM tz_at_source", "CREATE VIEW tz_at_nested AS SELECT * FROM tz_at"} {
		enginetest.RoleExecute(t, e, op, q)
	}
	ref := enginetest.RoleTableRef(t, e, "tz_at")
	definition := stored.ViewOf(e.Catalog.State.MustRelation(ref.Address))
	for _, name := range []string{"tz_at", "tz_at_nested"} {
		ast := enginetest.Statement(t, "SELECT explicit,local_value FROM "+name)
		description, err := e.Describe(op, ast)
		if err != nil {
			t.Fatal(err)
		}
		for _, prepared := range []bool{false, true} {
			enginetest.RoleExecute(t, e, op, "SET TIME ZONE 'America/New_York'")
			scope, err := e.StartStatement(op)
			if err != nil {
				t.Fatal(err)
			}
			if prepared {
				scope.Expected = &description
			}
			result, err := scope.Execute(ast, 0, nil)
			err = scope.Finish(err)
			if err != nil {
				t.Fatal(err)
			}
			enginetest.RoleExecute(t, e, op, "SET TIME ZONE 'Asia/Tokyo'")
			rows := enginetest.Tuples(result)
			result.Rows.Close()
			if !reflect.DeepEqual(rows, [][]driver.Value{{"2004-07-01 12:00:00", "2004-07-01 16:00:00"}}) {
				t.Fatalf("%s prepared=%t: %v", name, prepared, rows)
			}
		}
	}
	if stored.ViewOf(e.Catalog.State.MustRelation(ref.Address)) != definition {
		t.Fatal("execution mutated stored definition")
	}
}

func TestTimezoneReviewViewAtRemap(t *testing.T) {
	source := engine.New()
	for _, q := range []string{"CREATE TABLE tz_at_source(value TIMESTAMP,zone TEXT)", "INSERT INTO tz_at_source VALUES('2004-07-01 12:00','UTC')", "CREATE VIEW tz_at AS SELECT value AT TIME ZONE zone AS instant,value AT LOCAL AS local_value FROM tz_at_source"} {
		enginetest.Run(t, source, q)
	}
	ref := enginetest.RoleTableRef(t, source, "tz_at")
	definition := stored.ViewOf(source.Catalog.State.MustRelation(ref.Address))
	project := definition.Query().Root.(*plan.ProjectNode)
	for _, expression := range project.Expressions {
		original := expression.(functions.Timezone)
		before := original
		mapped, err := stored.RemapExpression(original, func(ref ids.ObjectRef) ids.ObjectRef {
			if ref != (ids.ObjectRef{}) {
				ref.Address.ObjectID += 1000
			}
			return ref
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		next := mapped.(functions.Timezone)
		if next.Info != original.Info || next.Local != original.Local {
			t.Fatal("remap changed usage, position, properties or local flag")
		}
		if !reflect.DeepEqual(original, before) {
			t.Fatal("remap mutated original expression")
		}
		if next.Value.(plan.ColumnExpr).Origin == original.Value.(plan.ColumnExpr).Origin {
			t.Fatal("value identity was not remapped")
		}
		if !original.Local && next.Zone.(plan.ColumnExpr).Origin == original.Zone.(plan.ColumnExpr).Origin {
			t.Fatal("zone identity was not remapped")
		}
	}
	target := engine.New()
	enginetest.Run(t, target, "CREATE TABLE sentinel(id INT)")
	if _, err := target.ReplaceCatalog(context.Background(), source, source.CatalogRead()); err != nil {
		t.Fatal(err)
	}
	result := enginetest.Run(t, target, "SELECT (instant AT TIME ZONE 'UTC')::TEXT,(local_value AT TIME ZONE 'UTC')::TEXT FROM tz_at")
	defer result.Rows.Close()
	if got := enginetest.Tuples(result); !reflect.DeepEqual(got, [][]driver.Value{{"2004-07-01 12:00:00", "2004-07-01 12:00:00"}}) {
		t.Fatal(got)
	}
	if stored.ViewOf(source.Catalog.State.MustRelation(ref.Address)) != definition {
		t.Fatal("catalog import mutated source definition")
	}
}

func TestTimezoneReviewViewAtValidation(t *testing.T) {
	e := engine.New()
	for _, q := range []string{"CREATE TABLE tz_at_source(value TIMESTAMP,zone TEXT)", "CREATE VIEW tz_at AS SELECT value AT TIME ZONE zone AS instant,TIMESTAMP '2004-07-01 12:00' AT LOCAL AS local_value FROM tz_at_source"} {
		enginetest.Run(t, e, q)
	}
	ref := enginetest.RoleTableRef(t, e, "tz_at")
	definition := stored.ViewOf(e.Catalog.State.MustRelation(ref.Address))
	if err := definition.ValidateLiterals(e.CatalogRead()); err != nil {
		t.Fatal(err)
	}
	for _, column := range []bool{false, true} {
		bad := definition.Parts()
		if column {
			bad.Capture.Columns = make(map[analyze.ViewLiteralPath]analyze.ViewColumn, len(definition.Columns()))
			for path, slot := range definition.Columns() {
				bad.Capture.Columns[path] = slot
			}
			for path := range bad.Capture.Columns {
				delete(bad.Capture.Columns, path)
				break
			}
		} else {
			bad.Capture.Literals = make(map[analyze.ViewLiteralPath]plan.LiteralExpr, len(definition.Literals()))
			for path, literal := range definition.Literals() {
				bad.Capture.Literals[path] = literal
			}
			for path := range bad.Capture.Literals {
				delete(bad.Capture.Literals, path)
				break
			}
		}
		if err := stored.NewView(bad).ValidateLiterals(e.CatalogRead()); err == nil {
			t.Fatalf("missing timezone child occurrence accepted: column=%t", column)
		}
	}
	if err := definition.ValidateLiterals(e.CatalogRead()); err != nil {
		t.Fatal("validation mutated stored definition", err)
	}
}
