package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// ColumnStorageInquiry owns only an authenticated operand recipe. Physical
// facts are read from the demanded Value, never cached on the expression.
// The private shared inquiry supplies the existing any/UNKNOWN protocol.
type ColumnStorageInquiry struct {
	expr.Info
	inquiry TypeInquiry
}

func bindColumnStorageInquiry(b Binder, raw parser.FunctionExpr) (expr.Expr, error) {
	return bindTypeInquiry(b, raw)
}

func (n ColumnStorageInquiry) Eval(ctx expr.Context) (sqltype.Value, error) {
	if ctx == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing expression context")
	}
	measurement, err := evaluationContext(ctx)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := n.Validate(); err != nil {
		return sqltype.Value{}, err
	}
	value, err := n.inquiry.Args[0].Eval(ctx)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := measurement.Err(); err != nil {
		return sqltype.Value{}, err
	}
	if value.IsNull() {
		return sqltype.Null(n.Usage.Type), nil
	}
	switch n.inquiry.Kind {
	case columnSizeInquiry:
		var size int32
		if n.inquiry.logical == sqltype.Unknown {
			text, e := value.Text()
			if e != nil {
				return sqltype.Value{}, e
			}
			size = int32(len(text) + 1)
		} else {
			size, err = sqltype.DatumSize(measurement, value)
			if err != nil {
				return sqltype.Value{}, err
			}
		}
		return sqltype.Integer(n.Usage.Type, int64(size))
	case columnCompressionInquiry:
		if method := value.DatumCompression(); method != "" {
			return sqltype.String(n.Usage.Type, method), nil
		}
	case columnToastInquiry:
		if id, ok := value.DatumToastChunkID(); ok {
			return sqltype.OIDValue(n.Usage.Type, id)
		}
	}
	return sqltype.Null(n.Usage.Type), nil
}

func (n ColumnStorageInquiry) OpenSource(ctx expr.Context) (expr.SourceCursor, error) {
	return expr.EvaluatedSource(n.Eval(ctx))
}
