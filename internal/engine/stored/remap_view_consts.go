package stored

import (
	"context"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

type logicalConst struct {
	source, value sqltype.Value
}

func nonNilContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func (m *ViewQueryRemapper) ctx() context.Context {
	if m == nil {
		return context.Background()
	}
	return nonNilContext(m.Context)
}

// Keep the logical datum until the final descriptor and collation are known.
// Its original payload handle is also how an enclosing released expression or
// Query reuses the same physical Const without remapping the destination again.
func (m *ViewQueryRemapper) rememberConst(payload *sqltype.NodeTreePayload, source, value sqltype.Value) {
	if m.pendingConsts == nil {
		m.pendingConsts = make(map[*sqltype.NodeTreePayload]logicalConst)
	}
	m.pendingConsts[payload] = logicalConst{source, value}
}

func (m *ViewQueryRemapper) constPending(payload *sqltype.NodeTreePayload) bool {
	constant, pending := m.pendingConsts[payload]
	return pending && !sqltype.SameDatum(constant.source, constant.value)
}

func (m *ViewQueryRemapper) scalar(node expr.Expr, opts ScalarRemap) (result expr.Expr, err error) {
	m.queryDepth++
	defer func() {
		m.queryDepth--
		if err == nil {
			err = m.ctx().Err()
		}
		if err != nil {
			result = nil
			if m.queryDepth == 0 {
				m.discard()
			}
		}
	}()
	if opts.RowRef == nil {
		opts.RowRef = m.Ref
	}
	if opts.Address == nil {
		opts.Address = m.addressMapper
	}
	result, err = remapScalar(m, node, &opts)
	if err != nil || m.referencesOnly {
		return result, err
	}
	result, _, err = m.retag(result, m.Type)
	return result, err
}
