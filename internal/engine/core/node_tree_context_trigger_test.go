package core_test

import (
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/viewcmds"
	"stuntgres/internal/parser"
)

func TestNodeTreeContextTriggerValidation(t *testing.T) {
	e, scope, read, relation, routine := triggerUnitFixture(t, "BEGIN RETURN NEW; END")
	definition := triggerUnitDefinition(t, read, relation, routine, "context_when", stored.TriggerUpdate)
	syntax, err := parser.Parse("SELECT NEW.v>5")
	if err != nil {
		t.Fatal(err)
	}
	raw := syntax[0].(*parser.Select).Targets[0]
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(scope.Op)
	var condition expr.Expr
	var query *parser.Select
	var binding analyze.Binding
	if err == nil {
		condition, query, binding, err = (viewcmds.ViewHost{TableHost: tablecmds.TableHost{DDLHost: core.DDLHost{E: e, Op: scope.Op}}}).BindTriggerWhen(auth, &analyze.RuleNamespace{Relation: relation, Ref: read.CatalogOwner().Domain.Ref(read.Epoch(), relation.Address()), Event: "UPDATE", Trigger: true}, raw, scope.Input)
	}
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	parts := definition.Parts()
	parts.When, parts.Binding = condition, &binding
	parts.Presentation, err = stored.FreezeQueryPresentation(read, ids.SessionToken{}, query, binding, false, false, 0, "", false)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := stored.ExpressionDependRefs(scope.Op.Context(), read, condition)
	if err != nil {
		t.Fatal(err)
	}
	parts.References = append(parts.References, refs...)
	definition, err = stored.NewTrigger(parts)
	if err != nil {
		t.Fatal(err)
	}
	relation = triggerUnitInstall(t, e, relation, definition)
	read = e.CatalogRead()
	literal := condition.(plan.ComparisonExpr).Right.(plan.LiteralExpr)
	if literal.ReleaseTree == nil {
		t.Fatal("authentic frozen WHEN literal lacks exact metadata")
	}
	before, err := literal.ReleaseTree.AppendPayload(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := relation.Triggers.Validate(read, relation); err != nil {
			t.Fatal(err)
		}
		if err := core.RelationProvider.Validate(read, relation); err != nil {
			t.Fatal("catalog provider bypassed pure WHEN validation", err)
		}
	}
	after := stored.TriggersOf(relation)[0].Parts().When.(plan.ComparisonExpr).Right.(plan.LiteralExpr)
	image, err := after.ReleaseTree.AppendPayload(t.Context(), nil)
	if err != nil || after.ReleaseTree != literal.ReleaseTree || string(image) != string(before) {
		t.Fatal("pure trigger validation replaced/mutated physical backing", err)
	}
	badParts := definition.Parts()
	badWhen := condition.(plan.ComparisonExpr)
	badLiteral := literal
	badLiteral.UnknownInput = &expr.UnknownInput{}
	badWhen.Right = badLiteral
	badParts.When = badWhen
	bad, err := stored.NewTrigger(badParts)
	if err != nil {
		t.Fatal(err)
	}
	if stored.TriggersPayload([]stored.Trigger{bad}).Validate(read, relation) == nil {
		t.Fatal("pure WHEN validation accepted malformed logical unknown marker")
	}
	badParts = definition.Parts()
	badParts.References = nil
	bad, err = stored.NewTrigger(badParts)
	if err == nil && stored.TriggersPayload([]stored.Trigger{bad}).Validate(read, relation) == nil {
		t.Fatal("pure WHEN validation accepted omitted dependency")
	}
	if err := relation.Triggers.Validate(read, relation); err != nil {
		t.Fatal("negative validation mutated authentic source", err)
	}
}
