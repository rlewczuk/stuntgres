package tablecmds_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestAlterTablespacePreparation(t *testing.T) {
	e, scope, auth, old := alterAddUnitScope(t)
	ref := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), old.Address())
	prepare := func(actions []parser.AlterTableAction) (table.AlterTablePreparation, error) {
		e.Mu.Lock()
		defer e.Mu.Unlock()
		return tablecmds.PrepareAlterTableActions(e, scope, scope.Op, auth, old, ref, actions)
	}
	action := func(name string) parser.AlterTableAction {
		return parser.AlterTableAction{Action: parser.SetTablespace, Tablespace: parser.Identifier{Text: name}}
	}
	missingType := parser.AlterTableAction{Action: parser.AlterColumnType, Column: parser.Identifier{Text: "absent"}}
	for _, tc := range []struct {
		actions       []parser.AlterTableAction
		code, message string
	}{
		{[]parser.AlterTableAction{action("missing")}, "42704", `tablespace "missing" does not exist`},
		{[]parser.AlterTableAction{action("pg_default"), action("missing")}, "42704", `tablespace "missing" does not exist`},
		{[]parser.AlterTableAction{action("pg_default"), action("pg_default")}, "42601", "cannot have multiple SET TABLESPACE subcommands"},
		{[]parser.AlterTableAction{action("pg_global"), action("pg_default")}, "42601", "cannot have multiple SET TABLESPACE subcommands"},
		{[]parser.AlterTableAction{missingType, action("missing")}, "42703", `column "absent" of relation "t" does not exist`},
		{[]parser.AlterTableAction{action("missing"), missingType}, "42704", `tablespace "missing" does not exist`},
		{[]parser.AlterTableAction{action("pg_global"), missingType}, "42703", `column "absent" of relation "t" does not exist`},
		{[]parser.AlterTableAction{missingType, action("pg_global")}, "42703", `column "absent" of relation "t" does not exist`},
	} {
		_, err := prepare(tc.actions)
		var got *sqlstate.Error
		if !errors.As(err, &got) || got.Code != tc.code || got.Message != tc.message {
			t.Fatal(tc, err)
		}
	}
	add := parser.AlterTableAction{Action: parser.AddColumn, Column: parser.Identifier{Text: "a"}}
	original := []parser.AlterTableAction{action("pg_default"), add}
	prepared, err := prepare(original)
	work, destination := prepared.Actions, prepared.Destination
	if err != nil || !reflect.DeepEqual(work, []parser.AlterTableAction{add}) || original[0].Action != parser.SetTablespace {
		t.Fatal(work, err, original)
	}
	if err := table.ValidateAlterTablespaceMove(destination); err != nil {
		t.Fatal(err)
	}
	prepared, err = prepare([]parser.AlterTableAction{action("pg_global"), add})
	work, destination = prepared.Actions, prepared.Destination
	if err != nil || !reflect.DeepEqual(work, []parser.AlterTableAction{add}) {
		t.Fatal("movement was not deferred", work, err)
	}
	var movement *sqlstate.Error
	if err := table.ValidateAlterTablespaceMove(destination); !errors.As(err, &movement) || movement.Code != "22023" || movement.Message != "only shared relations can be placed in pg_global tablespace" {
		t.Fatal(err)
	}
	// An earlier ADD must not invent a TYPE target in the original descriptor.
	addedType := parser.AlterTableAction{Action: parser.AlterColumnType, Column: parser.Identifier{Text: "new_column"}}
	added := parser.AlterTableAction{Action: parser.AddColumn, Column: addedType.Column}
	if _, err := prepare([]parser.AlterTableAction{added, addedType, action("missing")}); !errors.As(err, &movement) || movement.Code != "42703" {
		t.Fatal(err)
	}
}

func TestAlterTablespaceNoop(t *testing.T) {
	e, candidateScope, auth, old := alterAddUnitScope(t)
	before, roles, store, revision, epoch := e.Catalog.State, e.RoleStore.Published, e.Storage.Relations[old.Address()], old.Revision(), e.Catalog.State.Epoch()
	actions := []parser.AlterTableAction{{Action: parser.SetTablespace, Tablespace: parser.Identifier{Text: "pg_default"}}}
	e.Mu.Lock()
	prepared, err := tablecmds.PrepareAlterTableActions(e, candidateScope, candidateScope.Op, auth, old, e.Catalog.Domain.Ref(auth.Catalog.Epoch(), old.Address()), actions)
	e.Mu.Unlock()
	work, destination := prepared.Actions, prepared.Destination
	if err != nil || len(work) != 0 || e.Catalog.State != before || e.RoleStore.Published != roles || e.Storage.Relations[old.Address()] != store || old.Revision() != revision || e.Catalog.State.Epoch() != epoch {
		t.Fatal("default preparation changed authority/storage", work, err)
	}
	if err := table.ValidateAlterTablespaceMove(destination); err != nil {
		t.Fatal(err)
	}
	if table.InheritanceRecursiveAction(old, actions[0], false) || !table.TablespaceOnlyActions(actions) {
		t.Fatal("assignment propagated to descendants")
	}
	// A successful no-work utility must still pass the ordinary completion gate.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	op, done, err := enginetest.Operation(e, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	core.SetScopeWorked(scope, true)
	cancel()
	if err := scope.Finish(nil); !errors.Is(err, context.Canceled) {
		t.Fatal("no-op bypassed cancellation", err)
	}
}

func TestAlterTablespaceTypeCapture(t *testing.T) {
	e, scope, auth, old := alterAddUnitScope(t)
	ref := e.Catalog.Domain.Ref(auth.Catalog.Epoch(), old.Address())
	before, roles, revision := e.Catalog.State, e.RoleStore.Published, old.Revision()
	prepare := func(query string) (table.AlterTablePreparation, error) {
		statements, err := parser.Parse(query)
		if err != nil {
			t.Fatal(err)
		}
		e.Mu.Lock()
		defer e.Mu.Unlock()
		return tablecmds.PrepareAlterTableActions(e, scope, scope.Op, auth, old, ref, statements[0].(*parser.AlterTable).Actions)
	}
	for _, tc := range []struct {
		clause, code string
	}{
		{"ALTER a TYPE ats_missing_type", "42704"},
		{"ALTER a TYPE INT USING absent", "42703"},
		{"ALTER a TYPE INT USING a::text", "42804"},
		{`ALTER a TYPE INT COLLATE "C"`, "42804"},
		{"ALTER a TYPE TEXT COLLATE ats_missing_collation", "42704"},
	} {
		for _, first := range []bool{true, false} {
			query := "ALTER TABLE t " + tc.clause + ", SET TABLESPACE ats_missing"
			if !first {
				query = "ALTER TABLE t SET TABLESPACE ats_missing, " + tc.clause
			}
			_, err := prepare(query)
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) {
				t.Fatal(query, err)
			}
			if first && diagnostic.Code != tc.code || !first && (diagnostic.Code != "42704" || diagnostic.Message != `tablespace "ats_missing" does not exist`) {
				t.Fatal(query, diagnostic)
			}
			if e.Catalog.State != before || e.RoleStore.Published != roles || old.Revision() != revision || old.Columns[0].Usage.Type.ID() != sqltype.Int4 {
				t.Fatal("preparation published state", query)
			}
		}
	}
	// Both occurrences are cooked against the original INT4 row, without Eval:
	// the second expression is valid to bind but fails only on row execution.
	prepared, err := prepare("ALTER TABLE t ALTER a TYPE BIGINT USING a, SET TABLESPACE pg_default, ALTER a TYPE BIGINT USING 10/(a-a)")
	if err != nil || len(prepared.Types) != 2 || len(prepared.Actions) != 2 {
		t.Fatal(prepared, err)
	}
	for _, captured := range prepared.Types {
		if captured.Usage.Type.ID() != sqltype.Int8 || captured.Transformation.Attribute != old.Attributes[0] || captured.Transformation.Expression == nil || !captured.Transformation.Rewrite {
			t.Fatal("incomplete TYPE capture", captured)
		}
	}
	// The candidate consumes the completed expression; it must not consult a
	// second raw USING graph. This is the actual mutation seam, not a binder mock.
	action := prepared.Actions[0]
	action.Using = alterAddUnitAction(t, "ALTER TABLE t ALTER a TYPE BIGINT USING absent").Using
	next, consumed, err := tablecmds.AlterTypeCandidate(e, scope, scope.Op, auth, tablecmds.AlterTypeCandidateInput{
		Stage:            nil,
		Original:         old,
		Next:             old,
		Ref:              ref,
		AlterTableAction: action,
		Prepared:         prepared.Types[0],
	})
	if err != nil || next.Columns[0].Usage.Type.ID() != sqltype.Int8 || !reflect.DeepEqual(consumed, prepared.Types[0].Transformation) || old.Columns[0].Usage.Type.ID() != sqltype.Int4 {
		t.Fatal("candidate did not consume capture", next, consumed, err)
	}
}

func TestAlterTablespaceInheritanceTypeCapture(t *testing.T) {
	e, parent, child := inheritanceDMLPublishedGraph(t)
	before := e.CatalogRead()
	command := inheritanceAlterAdmissionScope(t, e, "postgres", "ALTER TABLE p ALTER i TYPE BIGINT USING i+1, SET TABLESPACE pg_default")
	// Bound column origins identify an attribute, not just its relation.
	// Keep the complete admitted identity, including owner and catalog epoch.
	rootColumn := command.scope.LockedRef
	rootColumn.Address.SubID = parent.Attributes[0]
	holder := inheritanceAlterAXHolder(t, e, child)
	result, joined := inheritanceAlterWorker(t, command, holder)
	state := inheritanceAlterPending(t, command, child)
	if len(state.Types) != 1 || state.Tablespace.Address.ObjectID != 1663 {
		t.Fatal("root lost original preparation", state.Types, state.Tablespace)
	}
	rootCapture := state.Types[0]
	assertRootOrigin := func(captured table.AlterTypePreparation) {
		t.Helper()
		columns := 0
		plan.WalkExpression(captured.Transformation.Expression, func(expression expr.Expr) {
			if column, ok := expression.(plan.ColumnExpr); ok {
				columns++
				if column.Origin != rootColumn || column.Slot != 0 || column.ResultUsage().Type.ID() != sqltype.Int4 {
					t.Fatalf("root USING lost original column binding: origin %v want %v, slot %d, usage %v", column.Origin, rootColumn, column.Slot, column.ResultUsage())
				}
			}
		})
		if columns != 1 || captured.Transformation.Attribute != parent.Attributes[0] {
			t.Fatal("root capture missing original attribute", columns, captured)
		}
	}
	assertRootOrigin(rootCapture)
	if e.CatalogRead().State() != before.State() {
		t.Fatal("root capture prematurely published")
	}
	holder.Finish(nil)
	if err := inheritanceAlterJoin(t, result, joined); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state.Types[0], rootCapture) || e.CatalogRead().State() != before.State() {
		t.Fatal("sole stage replaced capture or published before Finish")
	}
	assertRootOrigin(state.Types[0])
	if err := command.scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct {
		old  *catalog.Relation
		want int64
	}{{parent, 11}, {child, 21}} {
		current := e.CatalogRead().MustRelation(pair.old.Address())
		if current.Columns[0].Usage.Type.ID() != sqltype.Int8 || len(e.Storage.Relations[current.Address()].Versions) != 1 {
			t.Fatal("TYPE capture did not reach physical candidate", current)
		}
		value, err := e.Storage.Relations[current.Address()].Versions[0].Values[0].Integer()
		if err != nil || value != pair.want {
			t.Fatal("descendant did not use its original row", current.Name(), value, err)
		}
	}
	lockEmpty(t, e)
}

func inheritanceDMLPublishedGraph(t *testing.T) (*core.Engine, *catalog.Relation, *catalog.Relation) {
	t.Helper()
	e := engine.New()
	ps, p := queryCreateStage(t, e, "p", 1)
	if err := e.StageQueryTableRows(context.Background(), ps, p, [][]sqltype.Value{{inheritanceQueryInt(e, 10)}}, enginetest.CatalogTransaction(t, e)); err != nil {
		t.Fatal(err)
	}
	queryCreatePublish(t, e, ps)
	cs, c := queryCreateStage(t, e, "c", 1)
	c.Inheritance = &catalog.TableInheritance{Parents: inheritanceUnitParents(p.Address()), Columns: map[int32]catalog.InheritedColumn{c.Attributes[0]: {Origins: []catalog.InheritanceOrigin{{Parent: p.Address(), Attribute: p.Attributes[0]}}}}, NotNull: map[int32]catalog.InheritedConstraint{}, Checks: map[string]catalog.InheritedConstraint{}}
	if err := e.StageQueryTableRows(context.Background(), cs, c, [][]sqltype.Value{{inheritanceQueryInt(e, 20)}}, enginetest.CatalogTransaction(t, e)); err != nil {
		t.Fatal(err)
	}
	queryCreatePublish(t, e, cs)
	// Child publication may issue the parent's real subclass-marker revision.
	// Return the actual published identities, not pre-publication candidates.
	published := e.CatalogRead()
	return e, published.MustRelation(p.Address()), published.MustRelation(c.Address())
}

func inheritanceQueryInt(e *core.Engine, n int64) sqltype.Value {
	value, err := sqltype.Integer(enginetest.Usage(e, sqltype.Int4).Type, n)
	if err != nil {
		panic(err)
	}
	return value
}
