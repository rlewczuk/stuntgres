package core_test

import (
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

func TestIntarrayQueryAccepted(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE EXTENSION intarray")
	view := e.CatalogRead()
	installation := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"})).Installation
	reverse := int(sqltype.IntarrayQueryReverse)
	proc := view.MustProcedure(installation.Members[extension.IntarrayQueryProcedureStart+reverse])
	operator := view.MustOperator(installation.Members[extension.IntarrayQueryOperatorStart+reverse])
	enginetest.SessionSQL(t, s, "BEGIN")
	cycle := s.NewProtocolCycle()
	command := func(fn func(*core.StatementScope) error) { enginetest.PreparedFoldProtocolCommand(t, e, s, cycle, fn) }
	registry := core.PayloadOf(s).PreparedSQL
	parse := func() *core.PreparedDefinition {
		command(func(scope *core.StatementScope) error {
			_, err := scope.ParseProtocol("iq_owned", `SELECT '1&2'::query_int OPERATOR(public.~~) '{1,2}'::integer[] AS hit`, nil)
			return err
		})
		definition := registry.Lookup("iq_owned")
		if definition == nil || definition.Description.Analysis == nil || definition.Description.Folds == nil {
			t.Fatal("Parse did not install an owning prepared artifact")
		}
		if folds := definition.Description.Folds.Current(); folds.Generation != 0 || len(folds.Entries) != 0 {
			t.Fatal("Parse had already published values")
		}
		return definition
	}
	bind := func(name string) *core.PreparedBinding {
		command(func(scope *core.StatementScope) error {
			_, err := scope.BindProtocolPortal(name, "iq_owned", &enginetest.ProtocolReader{Data: make([]byte, 6)})
			return err
		})
		binding := registry.Binding(name)
		if binding == nil || binding.Resource == nil || binding.Resource.Root == nil || binding.Folds == nil || len(binding.Folds.Entries) == 0 {
			t.Fatal("Bind did not publish a private graph and accepted fold backing")
		}
		return binding
	}
	definition := parse()
	owner := definition.Description.Folds
	held := bind("iq_held")
	accepted := owner.Current()
	if accepted.Generation == 0 || len(accepted.Entries) == 0 || held.Folds.Generation != accepted.Generation || &held.Folds.Entries[0] != &accepted.Entries[0] {
		t.Fatal("first Bind did not adopt the definition's published backing")
	}
	index := -1
	for i, entry := range accepted.Entries {
		if entry.Callable == proc && entry.Operator == (ids.ObjectRef{}) {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("selected backing routine fold absent")
	}
	retained := accepted.Entries[index]
	if value, err := retained.Value.Boolean(); err != nil || !value || retained.Occurrence == 0 {
		t.Fatal("missing true value or lexical provenance on the published fold", err)
	}
	assertGraph := func(binding *core.PreparedBinding) {
		t.Helper()
		root := binding.Resource.Root
		if len(root.Expressions) != 1 {
			t.Fatal("missing actual portal projection")
		}
		selected, ok := root.Expressions[0].(plan.SelectedOperatorExpr)
		if !ok || selected.Operator != operator || selected.Ref != view.CatalogOwner().Domain.Ref(view.Epoch(), operator.Address()) || selected.RoutineReference != nil {
			t.Fatal("literal rewrite erased the written operator or moved routine ownership onto it")
		}
		literal, ok := selected.Provider.(plan.LiteralExpr)
		if !ok || literal.Value != retained.Value || literal.ResultUsage() != retained.Result || literal.Source != retained.Source || literal.Occurrence != retained.Occurrence || literal.RoutineReference != nil {
			t.Fatal("portal graph did not adopt the exact folded datum and occurrence")
		}
	}
	assertGraph(held)
	root := held.Resource.Root
	producer := core.PortalProducer(core.ProtocolPortalOf(held))
	sibling := bind("iq_sibling")
	assertGraph(sibling)
	if producer == nil || producer == core.PortalProducer(core.ProtocolPortalOf(sibling)) || sibling.Resource.Root == root ||
		sibling.Entry.Description.Folds != owner || sibling.Folds.Generation != accepted.Generation || &sibling.Folds.Entries[0] != &accepted.Entries[0] ||
		&owner.Current().Entries[0] != &accepted.Entries[0] {
		t.Fatal("equivalent Binds shared live graph state or copied immutable backing")
	}

	// Start a real publication on the old owner, then retire its statement while
	// both accepted bodies are still held. The unpublished private edit cannot
	// overwrite their backing, or publish into the same-name replacement.
	var late *core.FoldPublish
	op, err := s.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		e.Mu.Unlock()
		op.Done()
		t.Fatal(err)
	}
	environment, err := e.PreparedEnvironmentLocked(auth, true)
	if err == nil {
		late, err = core.BeginFoldPublish(&definition.Description, definition.Body, environment, auth.Catalog, nil)
	}
	e.Mu.Unlock()
	op.Done()
	if err != nil || late == nil || len(late.Group.Entries) <= index {
		t.Fatal("retained owner did not admit a private publication attempt", err)
	}
	late.Group.Entries = slices.Clone(late.Group.Entries)
	late.Group.Private = true
	late.Group.Entries[index].Value = sqltype.Null(retained.Result.Type)
	command(func(scope *core.StatementScope) error { return scope.CloseProtocolStatement("iq_owned") })
	retired := owner.Current()
	freshDefinition := parse()
	fresh := bind("iq_fresh")
	assertGraph(fresh)
	freshOwner := freshDefinition.Description.Folds
	freshFolds := freshOwner.Current()
	if owner.Live() || retired.Generation == accepted.Generation || freshDefinition == definition || freshOwner == owner || fresh.Resource.Root == root ||
		len(retired.Entries) == 0 || &retired.Entries[0] != &accepted.Entries[0] || len(freshFolds.Entries) <= index ||
		fresh.Folds.Generation != freshFolds.Generation || &freshFolds.Entries[0] == &accepted.Entries[0] || &fresh.Folds.Entries[0] != &freshFolds.Entries[0] ||
		!enginetest.SamePublishedFold(retained, freshFolds.Entries[index]) {
		t.Fatal("same SQL and Boolean value concealed shared backing or lost publication provenance")
	}
	command(func(scope *core.StatementScope) error {
		e.Mu.Lock()
		defer e.Mu.Unlock()
		current, err := e.AuthorizationLocked(scope.Op)
		if err != nil {
			return err
		}
		env, err := e.PreparedEnvironmentLocked(current, true)
		if err != nil {
			return err
		}
		if err := late.Accept(t.Context(), current.Catalog, env, e.Catalog.State.Epoch()); !errors.Is(err, ids.ErrCatalogReplaced) || late.Group.Sealed {
			t.Fatal("retired owner accepted its stale publication", err)
		}
		return nil
	})
	if held.Retired || sibling.Retired || held.Resource.Root != root || core.PortalProducer(core.ProtocolPortalOf(held)) != producer ||
		held.Folds.Generation != accepted.Generation || &held.Folds.Entries[0] != &accepted.Entries[0] ||
		!enginetest.SamePublishedFold(retained, held.Folds.Entries[index]) || !enginetest.SamePublishedFold(retained, sibling.Folds.Entries[index]) ||
		freshOwner.Current().Generation != freshFolds.Generation || &freshOwner.Current().Entries[0] != &freshFolds.Entries[0] {
		t.Fatal("retired attempt mutated a held body or the replacement's publication")
	}
	assertGraph(held)
	for _, name := range []string{"iq_held", "iq_fresh"} {
		rows := 0
		command(func(scope *core.StatementScope) error {
			_, err := scope.ExecuteProtocolPortal(name, 0, func(fields []session.ProtocolField) error {
				rows++
				if len(fields) != 1 || fields[0].Null || string(fields[0].Bytes) != "t" {
					t.Fatalf("portal %s emitted %v, want true", name, fields)
				}
				return nil
			}, nil, nil, core.CopyProtocolHooks{})
			return err
		})
		if rows != 1 {
			t.Fatalf("portal %s emitted %d rows, want one", name, rows)
		}
	}
	for _, name := range []string{"iq_held", "iq_sibling", "iq_fresh"} {
		command(func(scope *core.StatementScope) error { return scope.CloseProtocolPortal(name) })
	}
	sync, _, err := s.AcquireCommand(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = e.SyncProtocolCycle(sync, cycle)
	sync.Done()
	if err != nil {
		t.Fatal(err)
	}
	enginetest.SessionSQL(t, s, "ROLLBACK")
}
