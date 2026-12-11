package enginetests_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestGhstoreIOBinding(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION hstore")
	view := e.CatalogRead()
	ext := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "hstore"}))
	key := view.MustType(ext.Installation.Members[extension.HstoreGistKeyTypeSlot]).SQLType
	cstring, ok := view.LookupType(2275)
	if !ok || !key.IsGhstore() {
		t.Fatal("missing genuine ghstore I/O types")
	}
	b := enginetest.ExpressionBinder(t, t.Context(), e, sqltype.InputEnvironment{}, nil)
	null := parser.LiteralExpr{Value: parser.Value{Kind: parser.NullValue}}
	for _, tc := range []struct {
		slot      int
		direction sqltype.TypeIODirection
		argument  parser.Expr
		result    *sqltype.Descriptor
	}{
		{extension.HstoreGistKeyInputSlot, sqltype.TypeIOInput, null, key},
		{extension.HstoreGistKeyOutputSlot, sqltype.TypeIOOutput, parser.CastExpr{Child: null, TypeName: parser.TypeName{Name: "ghstore"}, Syntax: parser.PostfixCast}, cstring},
	} {
		procedure := view.MustProcedure(ext.Installation.Members[tc.slot])
		node, err := b.BindFunctionProvider(enginetest.FunctionCall(procedure.Name(), tc.argument))
		bound, ok := node.(functions.OpaqueTypeIO)
		if err != nil || !ok || bound.Datum != key || bound.Direction != tc.direction || bound.RoutineReference != procedure {
			t.Fatalf("%s did not bind its installed I/O role: %v", procedure.Name(), err)
		}
		value, err := bound.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context()}})
		if err != nil || !value.IsNull() || value.Type() != tc.result {
			t.Fatalf("%s strict NULL lost its result type: %v, %v", procedure.Name(), value, err)
		}
	}
	enginetest.RoleErrorPosition(t, e, op, "SELECT 'a'::ghstore", "0A000", "cannot accept a value of type ghstore", "", "8")
}
