package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// scalarLiteralInfo captures the released Const of one analyzed literal.
func (b *Binder) scalarLiteralInfo(usage sqltype.Usage, pos parser.Position, value sqltype.Value) (expr.Info, error) {
	info := b.Info(usage, pos, expr.Properties{})
	var err error
	if b.capturesReleaseScalar() {
		info.ReleaseTree, err = b.releaseConst(usage, value)
	}
	return info, err
}
