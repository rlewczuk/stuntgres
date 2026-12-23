package schemacmds_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// These are actual private binding/freezing/staging calls, not SQL execution.
func intaggUnitTemporaryView(t *testing.T, e *core.Engine, op *session.Operation, namespace *catalog.Namespace, name, call string) *catalog.Relation {
	t.Helper()
	raw := enginetest.Statement(t, "CREATE TEMP VIEW "+name+" AS SELECT "+namespace.Name()+"."+call+" AS v").(*parser.CreateView)
	stage, consumer, err := func() (*core.CatalogStage, *catalog.Relation, error) {
		e.Mu.Lock()
		defer e.Mu.Unlock()
		auth, err := e.AuthorizationLocked(op)
		if err != nil {
			return nil, nil, err
		}
		b, err := core.Describe(op.Context(), e.AnalysisHost(nil), raw, auth, ids.ObjectRef{}, sqltype.InputEnvironment{}, nil, nil)
		if err != nil {
			return nil, nil, err
		}
		oid, err := e.Catalog.AllocateOIDLocked()
		if err != nil {
			return nil, nil, err
		}
		rule, err := e.Catalog.AllocateOIDLocked()
		if err != nil {
			return nil, nil, err
		}
		revision, err := e.Catalog.RevisionLocked()
		if err != nil {
			return nil, nil, err
		}
		definition, err := view.FreezeDefinition(view.FreezeDefinitionInput{
			Allocator:   core.DDLHost{E: e},
			CatalogView: auth.Catalog,
			Owner:       core.CatalogSourceTemporaryOwner(auth),
			Syntax:      b.Syntax.(*parser.Select),
			Binding:     b,
			Barrier:     false,
			Invoker:     false,
			Rule:        rule,
			Kind:        catalog.ViewRelation,
			Temporary:   true,
		})
		if err != nil {
			return nil, nil, err
		}
		d := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}, ObjectNamespace: namespace.Address(), ObjectName: name, ObjectRevision: revision, Owner: namespace.Owner, RelationKind: catalog.ViewRelation, View: stored.ViewPayload(definition), Columns: append([]catalog.Column(nil), b.Query.Root.Schema()...), Index: map[string]int{"v": 0}, Attributes: []int32{1}, ColumnMeta: catalog.ColumnMetadata{HighWater: 1}}
		definition = definition.With(func(p *stored.ViewParts) { p.Consumer = d.Address() })
		d.View = stored.ViewPayload(definition)
		stage := e.BeginCatalogStage(auth.Catalog)
		if err := e.StageRowTypeLocked(stage, d); err != nil {
			e.DiscardCatalogStage(stage)
			return nil, nil, err
		}
		if err := stage.Create(d); err != nil {
			e.DiscardCatalogStage(stage)
			return nil, nil, err
		}
		return stage, d, nil
	}()
	if err != nil {
		t.Fatal(err)
	}
	defer e.DiscardCatalogStage(stage)
	extensionUnitPublish(t, e, op, stage)
	return consumer
}

func intaggUnitTemporaryDependencies(t *testing.T) {
	e := engine.New()
	op, done := extensionTemporaryOperation(t, e, "postgres")
	defer done()
	namespace := intarrayUnitTemporaryNamespace(t, e, op)
	extensionUnitPublish(t, e, op, intarrayUnitStage(t, e, op, "intagg", namespace.Name()))
	consumers := []*catalog.Relation{
		intaggUnitTemporaryView(t, e, op, namespace, "ia_unit_retained_aggregate", "int_array_aggregate(2)"),
		intaggUnitTemporaryView(t, e, op, namespace, "ia_unit_retained_enum", "int_array_enum('{2,2,NULL}')"),
	}
	before := e.CatalogRead()
	if err := engine.Reset(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	view := e.CatalogRead()
	if view.Epoch() == before.Epoch() {
		t.Fatal("replacement did not advance epoch")
	}
	for _, consumer := range consumers {
		if view.Get(consumer.Address()) != consumer {
			t.Fatal("TEMP consumer not retained exactly")
		}
		refs := stored.DependRefs{Context: context.Background(), Catalog: view}
		refs.Query(stored.ViewOf(consumer).Query().Root)
		if refs.Err != nil {
			t.Fatal("retained query dependency collection", refs.Err)
		}
		if len(stored.ViewOf(consumer).RoutineRefs()) != 1 {
			t.Fatal("missing real captured procedure")
		}
		for path, ref := range stored.ViewOf(consumer).RoutineRefs() {
			proc := before.MustProcedure(ref.Address)
			if view.Get(ref.Address) != proc {
				t.Fatal("TEMP procedure descriptor changed")
			}
			if _, exists := refs.Addresses[ref.Address]; !exists {
				t.Fatal("missing genuine retained procedure dependency")
			}
			if !stored.ViewReferenceValid(view, consumer, ref) {
				t.Fatal("exact contextual TEMP authority rejected")
			}
			if _, err := stored.ViewOf(consumer).IntaggRecipeProcedure(view, path, proc.Name()); err != nil {
				t.Fatal(err)
			}
			if err := enginetest.ValidateObjectRef(e, view, ref); err == nil {
				t.Fatal("ordinary stale ObjectRef was relaxed")
			}
			if err := extension.ValidateIntaggIdentity(view, proc, ref, proc.Name()); err == nil {
				t.Fatal("fresh intagg identity validator was relaxed")
			}
			if stored.ViewReferenceValid(engine.New().CatalogRead(), consumer, ref) {
				t.Fatal("foreign engine gained retained authority")
			}
			future := ref
			future.Epoch = view.Epoch() + 1
			if stored.ViewReferenceValid(view, consumer, future) {
				t.Fatal("future epoch gained retained authority")
			}
			impostor := *proc
			state := catalog.CloneState(view.State())
			state.SetDescriptor(ref.Address, &impostor)
			if stored.ViewReferenceValid(e.Catalog.Read(state), consumer, ref) {
				t.Fatal("same-address procedure clone gained captured authority")
			}
			if _, err := stored.ViewOf(consumer).IntaggRecipeProcedure(e.Catalog.Read(state), path, proc.Name()); err == nil {
				t.Fatal("recipe accepted substituted procedure descriptor")
			}
			unretained := *consumer
			if stored.ViewReferenceValid(view, &unretained, ref) {
				t.Fatal("uncaptured consumer clone gained contextual authority")
			}
			unretainedDefinition := *stored.ViewOf(consumer)
			if _, err := unretainedDefinition.IntaggRecipeProcedure(view, path, proc.Name()); err == nil {
				t.Fatal("recipe borrowed another retained view's authority")
			}
		}
	}
}

func intaggUnitValuesScope(t *testing.T) {
	e, _ := intaggUnitInstalled(t)
	for _, kind := range []string{"placement", "argument", "filter", "input"} {
		t.Run(kind, func(t *testing.T) {
			b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
			b.Clause.AggregateClause = "INSERT VALUES"
			b.Query.Hidden = []analyze.QueryQualifier{{Name: "outside"}}
			raw := parser.AggregateExpr{Name: "int_array_aggregate", Args: []parser.Expr{parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 1}}}}
			want := "42803"
			missing := parser.ColumnExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "missing"}}}}
			switch kind {
			case "argument":
				raw.Args[0], want = missing, "42703"
			case "filter":
				raw.Filter, want = missing, "42703"
			case "input":
				raw.Args[0], want = parser.LiteralExpr{Value: parser.Value{Kind: parser.StringValue, Text: "bad"}}, "22P02"
			}
			_, err := b.Bind(raw, analyze.ExpressionPolicy{Context: analyze.ProjectionContext})
			state, ok := err.(interface{ SQLState() string })
			if !ok || state.SQLState() != want {
				t.Fatal("VALUES precedence", kind, err, want)
			}
			if b.Query.Namespace != nil || len(b.Query.Hidden) != 1 || b.Query.Hidden[0].Name != "outside" || len(b.Target.Uses) != 0 || len(b.Grouping.Aggregates) != 0 || b.Clause.AggregateClause != "INSERT VALUES" {
				t.Fatal("VALUES diagnostic scope leaked into next expression")
			}
		})
	}
}
