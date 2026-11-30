package schemacmds_test

import (
	"errors"
	"fmt"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestIntarrayQueryProviderIdentity(t *testing.T) {
	e, ext, base := intarrayUnitInstalled(t)
	view := e.CatalogRead()
	installation := ext.Installation
	query := base.Address().ObjectID
	for i, want := range [...]struct {
		name, operator string
		left, right    ids.OID
		operation      sqltype.IntarrayQueryOperation
	}{
		{"boolop", "@@", 1007, query, sqltype.IntarrayQueryForward},
		{"rboolop", "~~", query, 1007, sqltype.IntarrayQueryReverse},
	} {
		slot := 44 + i
		p := view.MustProcedure(installation.Members[slot])
		signature := catalog.ProcedureSignature(fmt.Sprintf("%d,%d", want.left, want.right))
		if p.Name() != want.name || p.Signature != signature || p.Result != 16 || p.RoutineKind != catalog.FunctionRoutine ||
			!p.Strict || p.Volatility != expr.Immutable || p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 's'}) ||
			p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: want.name, Binary: "$libdir/_int", HasBinary: true}) ||
			p.Comment != "boolean operation with array" || p.Origin == nil || p.Origin.Installation != installation || p.Origin.Declaration != slot {
			t.Fatalf("slot %d: wrong predicate declaration: %+v", slot, p)
		}
		operation, ok := extension.IntarrayQueryProcedure(view, p)
		if !ok || operation != want.operation || extension.IntarrayQueryProcedureSymbol(operation) != want.name || !extension.IntarrayProcedureName(want.name) {
			t.Fatalf("slot %d: wrong executable role: %v, %t", slot, operation, ok)
		}
		if _, ok := extension.IntarraySortProcedure(view, p); ok {
			t.Fatalf("slot %d: query admitted as sort", slot)
		}
		for _, mutate := range []struct {
			name  string
			apply func(*catalog.Procedure)
		}{
			{"role", func(p *catalog.Procedure) { o := *p.Origin; o.Declaration = 44 + (i ^ 1); p.Origin = &o }},
			{"formal", func(p *catalog.Procedure) { p.Signature = "1007,1007" }},
			{"result", func(p *catalog.Procedure) { p.Result = 23 }},
			{"strictness", func(p *catalog.Procedure) { p.Strict = false }},
			{"volatility", func(p *catalog.Procedure) { p.Volatility = expr.Stable }},
			{"source", func(p *catalog.Procedure) { p.Display.Source = "_int_matchsel" }},
			{"library", func(p *catalog.Procedure) { p.Display.Binary = "$libdir/seg" }},
			{"provider", func(p *catalog.Procedure) { p.Implementation = extension.StockSeg }},
		} {
			bad := *p
			mutate.apply(&bad)
			state := catalog.CloneState(view.State())
			state.SetDescriptor(bad.Address(), &bad)
			current := e.Catalog.Read(state)
			if _, err := extension.ProcedureSymbol(current, &bad); err == nil {
				t.Fatalf("slot %d: forged %s admitted as a declaration", slot, mutate.name)
			}
			if _, ok := extension.IntarrayQueryProcedure(current, &bad); ok {
				t.Fatalf("slot %d: forged %s admitted as a predicate", slot, mutate.name)
			}
		}

		opSlot := 47 + i
		op := view.MustOperator(installation.Members[opSlot])
		if op.Name() != want.operator || op.Left != want.left || op.Right != want.right || op.Result != 16 ||
			op.Function != p.Address().ObjectID || op.Commutator != installation.Members[47+(i^1)].ObjectID ||
			op.Negator != 0 || op.Restriction != installation.Members[46].ObjectID || op.Join != 1303 || op.Hash || op.Merge ||
			op.Origin == nil || op.Origin.Installation != installation || op.Origin.Declaration != opSlot {
			t.Fatalf("slot %d: wrong operator declaration: %+v", opSlot, op)
		}
		for _, mutate := range []func(*catalog.Operator){
			func(o *catalog.Operator) { o.Left++ }, func(o *catalog.Operator) { o.Right++ },
			func(o *catalog.Operator) { o.Result++ }, func(o *catalog.Operator) { o.Function++ },
			func(o *catalog.Operator) { o.Commutator = o.Address().ObjectID },
			func(o *catalog.Operator) { o.Negator++ }, func(o *catalog.Operator) { o.Restriction++ },
			func(o *catalog.Operator) { o.Join++ }, func(o *catalog.Operator) { o.Hash = true }, func(o *catalog.Operator) { o.Merge = true },
		} {
			bad := *op
			mutate(&bad)
			state := catalog.CloneState(view.State())
			state.SetDescriptor(bad.Address(), &bad)
			if err := extension.StockIntarray.ValidateExtension(e.Catalog.Read(state), ext); err == nil {
				t.Fatalf("slot %d: forged operator admitted: %+v", opSlot, bad)
			}
		}
		cleared := *op
		cleared.Commutator = 0
		state := catalog.CloneState(view.State())
		state.SetDescriptor(cleared.Address(), &cleared)
		if err := catalog.ValidateInstalledClassOrigin(e.Catalog.Read(state), &cleared); err == nil {
			t.Fatalf("slot %d: cleared a commutator while the sealed peer still exists", opSlot)
		}
	}

	estimator := view.MustProcedure(installation.Members[46])
	if symbol, err := extension.ProcedureSymbol(view, estimator); err != nil || symbol != "_int_matchsel" || estimator.Name() != symbol ||
		estimator.Signature != "2281,26,2281,23" || estimator.Result != 701 || !estimator.Strict || estimator.Volatility != expr.Stable ||
		estimator.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 's'}) || estimator.Comment != "" {
		t.Fatalf("wrong estimator declaration: %+v (%v)", estimator, err)
	}
	if _, ok := extension.IntarrayQueryProcedure(view, estimator); ok {
		t.Fatal("estimator admitted as an executable query predicate")
	}
	if _, ok := extension.IntarraySortProcedure(view, estimator); ok {
		t.Fatal("estimator admitted as an executable sort routine")
	}
	owner, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	_, err := e.Execute(owner, enginetest.Statement(t, "PREPARE selected_query_estimator(internal) AS SELECT public._int_matchsel($1, 0::oid, $1, 0)"), 0, nil)
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "0A000" || diagnostic.Message != `functions accepting type "internal" cannot be called explicitly` {
		t.Fatalf("estimator was offered as a SQL callable: %v", err)
	}

	// The dynamic formal comes from the matching original type declaration,
	// not merely a descriptor with the same OID and codec shape.
	state := catalog.CloneState(view.State())
	forgedBase := *base
	forgedBase.Origin = nil
	state.SetDescriptor(base.Address(), &forgedBase)
	forged := e.Catalog.Read(state)
	if _, ok := extension.IntarrayQueryProcedure(forged, forged.MustProcedure(installation.Members[44])); ok {
		t.Fatal("query formal without original provenance admitted")
	}

	enginetest.RoleExecute(t, e, owner, "ALTER FUNCTION boolop(integer[],query_int) RENAME TO selected_query_boolop")
	enginetest.RoleExecute(t, e, owner, "ALTER EXTENSION intarray DROP FUNCTION selected_query_boolop(integer[],query_int)")
	current := e.CatalogRead()
	p := current.MustProcedure(installation.Members[44])
	if operation, ok := extension.IntarrayQueryProcedure(current, p); !ok || operation != sqltype.IntarrayQueryForward ||
		p.Name() != "selected_query_boolop" || p.Origin.Installation != installation || p.Extension != (ids.ObjectAddress{}) {
		t.Fatal("lawful rename or membership change lost executable provenance")
	}

	t.Run("late_collision", func(t *testing.T) {
		target := engine.New()
		owner, done := enginetest.RoleOperation(t, target, "postgres")
		defer done()
		// Preserve a genuine fixed-signature estimator as the incumbent. Its
		// collision occurs after staging both predicates and all earlier roles.
		enginetest.RoleExecute(t, target, owner, "CREATE EXTENSION intarray")
		enginetest.RoleExecute(t, target, owner, "ALTER EXTENSION intarray DROP FUNCTION _int_matchsel(internal,oid,internal,integer)")
		enginetest.RoleExecute(t, target, owner, "DROP EXTENSION intarray CASCADE")
		before := target.Catalog.State
		target.Mu.Lock()
		stage, err := schemacmds.StageExtensionLocked(target, &core.StatementScope{Op: owner}, &parser.CreateExtension{Name: parser.Identifier{Text: "intarray"}})
		target.Mu.Unlock()
		extensionUnitDiscardFailed(t, target, stage)
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "42723" || diagnostic.Message != `function "_int_matchsel" already exists with same argument types` ||
			diagnostic.Context != "SQL statement \"CREATE FUNCTION _int_matchsel(internal, oid, internal, integer)\nRETURNS float8\nAS '$libdir/_int'\nLANGUAGE C STRICT STABLE PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 51" ||
			target.Catalog.State != before {
			t.Fatalf("late query collision did not preserve the published catalog: %v", err)
		}
	})
}
