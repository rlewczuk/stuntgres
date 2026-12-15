package sqltype

import "fmt"

func (w *releaseDatumWriter) ftsDatum(v Value) error {
	var size int
	var err error
	if v.typ.BaseType().id == TSVector {
		if v.ftsVectorPayload() == nil {
			return fmt.Errorf("invalid PostgreSQL tsvector Const")
		}
		size, err = v.ftsVectorPayload().WritePostgresDatum(w.ctx, nil)
	} else {
		if v.ftsQueryPayload() == nil {
			return fmt.Errorf("invalid PostgreSQL tsquery Const")
		}
		size, err = v.ftsQueryPayload().WritePostgresDatum(w.ctx, nil)
	}
	if err != nil {
		return err
	}
	at, err := w.reserve(size)
	if err != nil {
		return err
	}
	if w.data != nil {
		var actual int
		if v.typ.BaseType().id == TSVector {
			actual, err = v.ftsVectorPayload().WritePostgresDatum(w.ctx, w.data[at:at+size])
		} else {
			actual, err = v.ftsQueryPayload().WritePostgresDatum(w.ctx, w.data[at:at+size])
		}
		if err != nil {
			return err
		}
		if actual != size {
			return fmt.Errorf("PostgreSQL text-search Const size changed")
		}
	}
	return nil
}
