package sqltype

import "fmt"

func (w *releaseDatumWriter) catalogVector(v Value) error {
	d := v.typ.BaseType()
	if !d.IsCatalogVector() || !v.validCatalogVectorPayload() {
		return fmt.Errorf("invalid PostgreSQL catalog vector Const")
	}
	if err := w.word(4, 1); err != nil {
		return err
	}
	if err := w.word(4, 0); err != nil {
		return err
	}
	if err := w.word(4, uint64(d.element.id)); err != nil {
		return err
	}
	if err := w.word(4, uint64(len(v.arrayPayload().elements))); err != nil {
		return err
	}
	if err := w.word(4, 0); err != nil {
		return err
	}
	for _, value := range v.arrayPayload().elements {
		if value.null || value.typ != d.element {
			return fmt.Errorf("invalid PostgreSQL catalog vector element")
		}
		if err := w.datum(value); err != nil {
			return err
		}
	}
	return nil
}

func (w *releaseDatumWriter) queryIntDatum(v Value) error {
	if v.queryIntPayload() == nil {
		return fmt.Errorf("invalid PostgreSQL query_int Const")
	}
	if err := w.word(4, uint64(len(v.queryIntPayload().nodes))); err != nil {
		return err
	}
	// The native immutable arena and released ITEM array are both postfix.
	for i, node := range v.queryIntPayload().nodes {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		typ, left, value := uint64(2), int64(0), node.value
		if node.op != 'v' {
			typ, value = 3, int32(node.op)
			left = int64(node.left - i)
			if node.op == '!' {
				left = -1
			}
			if left < -32768 || left >= 0 {
				return fmt.Errorf("invalid PostgreSQL query_int back link")
			}
		}
		if err := w.word(2, typ); err != nil {
			return err
		}
		if err := w.word(2, uint64(left)); err != nil {
			return err
		}
		if err := w.word(4, uint64(value)); err != nil {
			return err
		}
	}
	return nil
}
