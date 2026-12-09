package enginetests_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestPgTrgmGtrgmIOAuthority(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION pg_trgm")
	view, ext, _, _ := pgTrgmIndexCatalog(t, e)
	base := view.MustType(ext.Installation.Members[26])
	input := view.MustProcedure(ext.Installation.Members[27])
	output := view.MustProcedure(ext.Installation.Members[28])
	null := parser.LiteralExpr{Value: parser.Value{Kind: parser.NullValue}}
	for _, tc := range []struct {
		p         *catalog.Procedure
		arg       parser.Expr
		direction sqltype.TypeIODirection
	}{
		{input, null, sqltype.TypeIOInput},
		{output, parser.CastExpr{Child: null, TypeName: parser.TypeName{Name: "gtrgm"}, Syntax: parser.PostfixCast}, sqltype.TypeIOOutput},
	} {
		t.Run(tc.p.Name(), func(t *testing.T) {
			capture, err := catalog.CaptureTypeIO(view, base.SQLType, tc.direction)
			if err != nil || capture.Helper != tc.p || capture.Type != base {
				t.Fatal("implicit I/O capture did not authenticate the exact declaration", err)
			}
			binder := enginetest.ExpressionBinder(t, t.Context(), e, sqltype.InputEnvironment{}, nil)
			raw := enginetest.FunctionCall(tc.p.Name(), tc.arg)
			expr, err := binder.BindFunctionProvider(raw)
			if err != nil {
				t.Fatal("actual SQL I/O declaration failed selection", err)
			}
			node, ok := expr.(functions.OpaqueTypeIO)
			if !ok || node.Direction != tc.direction || node.Datum != base.SQLType || node.RoutineReference != tc.p || node.Ref.Address != tc.p.Address() {
				t.Fatal("direct I/O was not bound to the authentic opaque type helper", expr)
			}
			state := catalog.CloneState(view.State())
			forged := *tc.p
			forged.Origin = nil
			state.SetDescriptor(forged.Address(), &forged)
			if _, err := catalog.CaptureTypeIO(view.WithState(state), base.SQLType, tc.direction); err == nil {
				t.Fatal("same address, name and implementation spoofed type I/O origin")
			}
		})
	}
}
