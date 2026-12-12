package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) bindSelectedOpaqueIO(raw parser.FunctionExpr, selected sqlCallableSelection) (expr.Expr, error) {
	procedure := selected.Procedure
	view := selected.auth.ReadCatalog()
	installation, ok := catalog.OriginInstallation(procedure)
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing opaque type I/O origin")
	}
	typeSlot := 3 // intbig_gkey
	switch procedure.Implementation {
	case extension.StockPgTrgm:
		typeSlot = extension.PgTrgmGtrgmTypeSlot
	case extension.StockHstore:
		typeSlot = extension.HstoreGistKeyTypeSlot
	case extension.StockLtree:
		typeSlot = extension.LtreeGiSTStorageTypeSlot
	}
	if typeSlot >= len(installation.Members) {
		return nil, fmt.Errorf("stuntgres: missing opaque I/O type role")
	}
	base, ok := view.Type(installation.Members[typeSlot])
	if !ok || (!base.SQLType.IsIntbigGkey() && !base.SQLType.IsGtrgm() && !base.SQLType.IsGhstore() && !base.SQLType.IsLtreeGiST()) || !catalog.SameInstallation(base, installation) {
		return nil, fmt.Errorf("stuntgres: missing opaque I/O type role")
	}
	input, output, installed, err := catalog.InstalledTypeIO(view, base)
	if err != nil {
		return nil, err
	}
	if !installed || procedure != input && procedure != output {
		return nil, fmt.Errorf("stuntgres: invalid opaque type I/O role")
	}
	direction := sqltype.TypeIOOutput
	if procedure == input {
		direction = sqltype.TypeIOInput
	}
	if err := functions.ValidateCallSyntax(b, raw); err != nil {
		return nil, err
	}
	if err := functions.CallDecorationError(raw); err != nil {
		return nil, err
	}
	if len(raw.Args) != 1 || len(raw.ArgNames) != 0 || raw.Variadic || len(selected.Inputs) != 1 {
		return nil, b.CallSignatureError(raw)
	}
	arg := selected.args[0]
	if arg == nil {
		operand, err := b.comparisonOperand(raw.Args[0])
		if err != nil {
			return nil, err
		}
		arg, err = b.CoerceConditional(operand, selected.Inputs[0], "function")
		if err != nil {
			return nil, err
		}
	}
	result, ok := b.authorityType(selected.auth, sqltype.ID(procedure.Result))
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing opaque I/O result")
	}
	properties := expr.MergeProperties(expr.Properties{Volatility: expr.Immutable}, arg.Properties())
	info := b.Info(result.Usage(), raw.Pos, properties)
	info.RoutineReference = procedure
	ref := view.CatalogOwner().Domain.Ref(view.Epoch(), procedure.Address())
	b.dependency(ref, procedure.Revision())
	node := functions.OpaqueTypeIO{
		Info:      info,
		Arg:       arg,
		Formal:    selected.Inputs[0].Type,
		Datum:     base.SQLType,
		Ref:       ref,
		Member:    uint8(procedure.Origin.Declaration),
		Direction: direction,
		Namespace: view.Get(procedure.Namespace()).Name(),
		Name:      procedure.Name(),
	}
	return node, node.Validate()
}
