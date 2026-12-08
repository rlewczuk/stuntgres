package proc

import (
	"context"
	"fmt"
	"stuntgres/internal/sqltype"
)

// Const captures a typed declaration datum under the producer's context. The
// caller supplies the actual catalog descriptor, never an output/send image.
func (a *DeclarationAnalysis) Const(ctx context.Context, typ *sqltype.Descriptor, input string, null bool) *sqltype.NodeTreePayload {
	if a.err != nil {
		return nil
	}
	if typ == nil {
		a.err = fmt.Errorf("stuntgres: missing declaration Const type")
		return nil
	}
	value := sqltype.Null(typ)
	var err error
	if !null {
		value, err = typ.Input(ctx, input, -1)
	}
	if err == nil {
		var p *sqltype.NodeTreePayload
		p, err = sqltype.NewNodeTreeConst(ctx, typ.Usage(), value)
		if err == nil {
			return p
		}
	}
	a.err = err
	return nil
}
func (a *DeclarationAnalysis) Datum(ctx context.Context, usage sqltype.Usage, value sqltype.Value) *sqltype.NodeTreePayload {
	if a.err != nil {
		return nil
	}
	p, err := sqltype.NewNodeTreeConst(ctx, usage, value)
	if err != nil {
		a.err = err
	}
	return p
}
