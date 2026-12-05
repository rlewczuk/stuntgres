package enginetests_test

import (
	"maps"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestIntarrayQueryStoredOwnership(t *testing.T) {
	source, target := engine.New(), engine.New()
	ss, ts := enginetest.StartSession(t, source, nil), enginetest.StartSession(t, target, nil)
	enginetest.SessionSQL(t, ts, "CREATE TEMP SEQUENCE iq_kept START 10")
	_, description := enginetest.PreparedDescription(t, target, ts, "SELECT nextval('iq_kept')")
	kept := description.Sequences.Constants[0].Ref.Address
	predecessor := target.CatalogRead()

	// Put the source's first extension member at a genuinely retained TEMP
	// OID. The extension itself takes the preceding OID; replacement must
	// remint query_int rather than just re-own an equal numeric identity.
	source.Mu.Lock()
	for source.Catalog.NextOID()+1 < kept.ObjectID {
		if _, err := source.Catalog.AllocateOIDLocked(); err != nil {
			source.Mu.Unlock()
			t.Fatal(err)
		}
	}
	source.Mu.Unlock()
	for _, sql := range []string{
		"CREATE EXTENSION intarray",
		"CREATE TABLE iq_owned(a integer[], q query_int)",
		"INSERT INTO iq_owned VALUES ('{1,2}', '1&2')",
		`CREATE VIEW iq_owned_view AS SELECT a OPERATOR(public.@@) q AS f,
			q OPERATOR(public.~~) a AS r, public.boolop(a,q) AS bf, public.rboolop(q,a) AS br FROM iq_owned`,
	} {
		enginetest.SessionSQL(t, ss, sql)
	}
	before := source.CatalogRead()
	oldRelation, oldDefinition, oldRoot, oldType, oldCalls := intarrayQueryStoredCapture(t, before)
	if ids.OID(oldType.ID()) != kept.ObjectID {
		t.Fatal("fixture did not collide with the live TEMP OID", oldType.ID(), kept)
	}
	oldDependencies := append([]catalog.ExpressionDependency(nil), oldDefinition.Dependencies()...)
	oldOperators, oldRoutines := maps.Clone(oldDefinition.Parts().Capture.OperatorRefs), maps.Clone(oldDefinition.RoutineRefs())

	identity := func(d *sqltype.Descriptor) *sqltype.Descriptor { return d }
	if _, changed, err := stored.RetagTypes(before, oldCalls[1], identity); err != nil || changed {
		t.Fatal("authentic identity retag changed the capture", changed, err)
	}
	bad := oldCalls[1]
	foreign := *bad.Formals[0]
	bad.Formals[0] = &foreign
	column := bad.Args[0].(plan.ColumnExpr)
	column.Usage.Type = &foreign
	bad.Args[0] = column
	if _, _, err := stored.RetagTypes(before, bad, identity); err == nil {
		t.Fatal("same-OID but foreign query_int generation accepted")
	}
	bad = oldCalls[1]
	future := *selectedDependencyProcedure(t, bad)
	future.ObjectRevision++
	bad.RoutineReference = &future
	if _, _, err := stored.RetagTypes(before, bad, identity); err == nil {
		t.Fatal("unpublished source routine revision accepted")
	}

	if _, err := target.ReplaceCatalog(t.Context(), source, before); err != nil {
		t.Fatal(err)
	}
	after := target.CatalogRead()
	newRelation, newDefinition, newRoot, newType, newCalls := intarrayQueryStoredCapture(t, after)
	if newType == oldType || newType.ID() == oldType.ID() || after.State() == predecessor.State() || after.Epoch() == predecessor.Epoch() ||
		newRelation == oldRelation || newDefinition == oldDefinition || newRoot == oldRoot || &newRoot.Expressions[0] == &oldRoot.Expressions[0] ||
		&newDefinition.Dependencies()[0] == &oldDefinition.Dependencies()[0] {
		t.Fatal("import reused source or predecessor backing")
	}
	for i, next := range newCalls {
		old := oldCalls[i]
		if next.Ref == old.Ref || next.RoutineReference == old.RoutineReference || next.Occurrence != old.Occurrence || next.Source != old.Source {
			t.Fatalf("import lost destination authority or original occurrence at projection %d", i)
		}
	}
	if source.CatalogRead().State() != before.State() || stored.ViewOf(before.MustRelation(oldRelation.Address())) != oldDefinition || oldDefinition.Query().Root != oldRoot ||
		!reflect.DeepEqual(oldDefinition.Dependencies(), oldDependencies) || !maps.Equal(oldDefinition.Parts().Capture.OperatorRefs, oldOperators) || !maps.Equal(oldDefinition.RoutineRefs(), oldRoutines) {
		t.Fatal("import mutated the retained source generation")
	}
	if after.Get(kept) != predecessor.Get(kept) {
		t.Fatal("import replaced the TEMP collision owner")
	}
	enginetest.SequenceScalar(t, ts, "SELECT nextval('iq_kept')", 10)
	enginetest.SequenceScalar(t, ts, "SELECT count(*) FROM iq_owned_view WHERE f AND r AND bf AND br", 1)
}

func intarrayQueryStoredCapture(t *testing.T, view catalog.Read) (*catalog.Relation, *stored.View, *plan.ProjectNode, *sqltype.Descriptor, [4]functions.IntarrayQuery) {
	t.Helper()
	namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	relation := func(name string) *catalog.Relation {
		return view.MustRelation(view.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: name}))
	}
	owner, input := relation("iq_owned_view"), relation("iq_owned")
	definition := stored.ViewOf(owner)
	if err := definition.Validate(view, owner); err != nil {
		t.Fatal(err)
	}
	root, ok := definition.Query().Root.(*plan.ProjectNode)
	if !ok || len(root.Expressions) != 4 {
		t.Fatal("missing frozen projection")
	}
	installation := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"})).Installation
	queryType := view.MustType(installation.Members[0]).SQLType
	columns := [2]ids.ObjectAddress{input.Address(), input.Address()}
	for i := range columns {
		columns[i].SubID = input.Attributes[i]
	}
	ref := func(d catalog.Descriptor) ids.ObjectRef {
		return view.CatalogOwner().Domain.Ref(view.Epoch(), d.Address())
	}
	assertLifetime := func(d catalog.Descriptor) {
		t.Helper()
		for _, dep := range definition.Dependencies() {
			if dep.Ref == ref(d) && dep.Revision == d.Revision() && dep.Purpose == catalog.DefinitionDependency {
				return
			}
		}
		t.Fatalf("missing executable lifetime for %s (%v)", d.Name(), ref(d))
	}
	operatorRefs, routineRefs := definition.Parts().Capture.OperatorRefs, definition.RoutineRefs()
	if len(operatorRefs) != 2 || len(routineRefs) != 2 {
		t.Fatal("syntax capture contains an unwritten operator or routine", operatorRefs, routineRefs)
	}
	var calls [4]functions.IntarrayQuery
	for i, node := range root.Expressions {
		operation := sqltype.IntarrayQueryOperation(i % 2)
		slot := extension.IntarrayQueryProcedureStart + int(operation)
		current := view.MustProcedure(installation.Members[slot])
		provider, written, references := node, catalog.Descriptor(current), routineRefs
		if i < 2 {
			selected, ok := node.(plan.SelectedOperatorExpr)
			operator := view.MustOperator(installation.Members[extension.IntarrayQueryOperatorStart+int(operation)])
			if !ok || selected.Ref != ref(operator) || selected.Operator != operator || selected.RoutineReference != nil || operator.Function != current.Address().ObjectID {
				t.Fatalf("projection %d lost its independently owned operator", i)
			}
			provider, written, references = selected.Provider, operator, operatorRefs
		}
		found := false
		for path, captured := range references {
			if path.Target == i && captured == ref(written) {
				found = true
			}
		}
		if !found {
			t.Fatalf("projection %d lost its written capture %v: %v", i, ref(written), references)
		}
		call, ok := provider.(functions.IntarrayQuery)
		if !ok || call.Ref != ref(current) || call.Operation != operation || int(call.Member) != slot || call.Occurrence == 0 {
			t.Fatalf("projection %d lost provider role/occurrence", i)
		}
		captured := selectedDependencyProcedure(t, call)
		if !routine.SameRoutineDeclaration(current, captured) || captured.Revision() != current.Revision() || captured.Origin.Installation != installation {
			t.Fatalf("projection %d retained a non-current provider capability", i)
		}
		for argument, value := range call.Args {
			columnIndex := (argument + int(operation)) % 2
			column, ok := value.(plan.ColumnExpr)
			formal := input.Columns[columnIndex].Usage.Type
			owned, present := view.LookupType(formal.ID())
			if !ok || column.Origin != view.CatalogOwner().Domain.Ref(view.Epoch(), columns[columnIndex]) ||
				!present || owned != formal || column.Usage.Type != formal || call.Formals[argument] != formal || columnIndex == 1 && formal != queryType {
				t.Fatalf("projection %d argument %d lost lexical column/formal generation", i, argument)
			}
		}
		assertLifetime(current)
		assertLifetime(written)
		refs, err := stored.ExpressionDependRefs(t.Context(), view, node)
		selectedDependencySet(t, refs, err, columns[0], columns[1], written.Address())
		calls[i] = call
	}
	if _, err := stored.ViewDefinitionSQL(t.Context(), view, owner, stored.Presentation{}); err != nil {
		t.Fatal("could not render the stored operator/routine captures", err)
	}
	return owner, definition, root, queryType, calls
}
