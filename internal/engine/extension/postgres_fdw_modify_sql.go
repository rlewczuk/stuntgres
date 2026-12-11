package extension

import (
	"errors"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
)

func newPostgresFDWModify(request catalog.ForeignRequest, session catalog.PostgresFDWSession, spec catalog.PostgresFDWModifySpec) (*postgresFDWModify, error) {
	if spec.Direct != nil {
		return newPostgresFDWDirectModify(request, spec)
	}
	m := &postgresFDWModify{operation: spec.Operation, batchSize: 1, returnCTID: spec.ReturnCTID}
	name := postgresFDWRelationName(request)
	var query strings.Builder
	switch spec.Operation {
	case catalog.ForeignInsert:
		m.tagPrefix = "INSERT 0 "
		query.WriteString("INSERT INTO ")
		query.WriteString(name)
		if len(spec.WriteColumns) > 0 {
			query.WriteByte('(')
		}
	case catalog.ForeignUpdate:
		if len(spec.WriteColumns) == 0 || spec.DoNothing {
			return nil, errors.New("stuntgres: postgres_fdw invalid update layout")
		}
		m.tagPrefix = "UPDATE "
		query.WriteString("UPDATE ")
		query.WriteString(name)
		query.WriteString(" SET ")
	case catalog.ForeignDelete:
		if len(spec.WriteColumns) != 0 || spec.DoNothing {
			return nil, errors.New("stuntgres: postgres_fdw invalid delete layout")
		}
		m.tagPrefix = "DELETE "
		query.WriteString("DELETE FROM ")
		query.WriteString(name)
	default:
		return nil, errors.New("stuntgres: postgres_fdw invalid modification operation")
	}

	m.writeSlots = make([]int, len(spec.WriteColumns))
	previousSlot := -1
	for i, column := range spec.WriteColumns {
		mapped, err := postgresFDWModifyColumnName(request, column)
		if err != nil {
			return nil, err
		}
		if column.Slot <= previousSlot {
			return nil, errors.New("stuntgres: postgres_fdw unordered write columns")
		}
		previousSlot = column.Slot
		if i != 0 {
			query.WriteString(", ")
		}
		query.WriteString(mapped)
		if column.Default {
			m.writeSlots[i] = -1
		} else {
			m.writeSlots[i] = column.Slot
			m.rowParams++
		}
		if spec.Operation == catalog.ForeignUpdate {
			query.WriteString(" = ")
			if column.Default {
				query.WriteString("DEFAULT")
			} else {
				postgresFDWAppendParameter(&query, m.rowParams+1) // $1 is ctid.
			}
		}
	}

	if spec.Operation == catalog.ForeignInsert {
		if m.rowParams > catalog.PostgresFDWParameterLimit {
			return nil, errors.New("stuntgres: postgres_fdw insert parameter limit exceeded")
		}
		size, err := postgresIntegerOption(request, "batch_size", "1")
		if err != nil {
			return nil, err
		}
		m.batchSize = postgresFDWEffectiveBatchSize(spec, int(size), m.rowParams)
		if len(m.writeSlots) == 0 {
			query.WriteString(" DEFAULT VALUES")
		} else {
			query.WriteString(") VALUES ")
			postgresFDWAppendInsertRow(&query, m.writeSlots, 0)
		}
		m.valuesEnd = query.Len()
		if spec.DoNothing {
			query.WriteString(" ON CONFLICT DO NOTHING")
		}
	} else {
		if m.rowParams >= catalog.PostgresFDWParameterLimit {
			return nil, errors.New("stuntgres: postgres_fdw modification parameter limit exceeded")
		}
		query.WriteString(" WHERE " + postgresFDWIdentityColumn + " = $1")
	}

	if width := len(spec.ReturnColumns); width > 0 || spec.ReturnCTID {
		if width > 0 {
			m.row = make(catalog.ForeignRow, width)
		}
		query.WriteString(" RETURNING ")
		for i, column := range spec.ReturnColumns {
			mapped, err := postgresFDWModifyColumnName(request, column)
			if err != nil {
				return nil, err
			}
			if column.Default {
				return nil, errors.New("stuntgres: postgres_fdw invalid returned column")
			}
			if err := m.decoder.addColumn(session, column.Attribute, i, width); err != nil {
				return nil, err
			}
			if i != 0 {
				query.WriteString(", ")
			}
			query.WriteString(mapped)
		}
		if spec.ReturnCTID {
			if width > 0 {
				query.WriteString(", ")
			}
			query.WriteString(postgresFDWIdentityColumn)
		}
	}
	m.singleSQL = query.String()
	return m, nil
}

func postgresFDWModifyColumnName(request catalog.ForeignRequest, column catalog.PostgresFDWModifyColumn) (string, error) {
	slot := column.Slot
	if slot < 0 || slot >= len(request.Columns) || column.Attribute <= 0 || request.Columns[slot].Attribute != column.Attribute {
		return "", errors.New("stuntgres: postgres_fdw invalid modification column layout")
	}
	return postgresFDWColumnName(request.Columns[slot]), nil
}

func postgresFDWEffectiveBatchSize(spec catalog.PostgresFDWModifySpec, configured, rowParams int) int {
	if spec.HasReturning || spec.ReturnCTID || spec.RowByRow || len(spec.ReturnColumns) != 0 || len(spec.WriteColumns) == 0 {
		return 1
	}
	if rowParams > 0 {
		return min(configured, catalog.PostgresFDWParameterLimit/rowParams)
	}
	return configured
}

func postgresFDWAppendInsertRow(query *strings.Builder, slots []int, p int) int {
	query.WriteByte('(')
	for i, slot := range slots {
		if i != 0 {
			query.WriteString(", ")
		}
		if slot < 0 {
			query.WriteString("DEFAULT")
		} else {
			p++
			postgresFDWAppendParameter(query, p)
		}
	}
	query.WriteByte(')')
	return p
}

func postgresFDWAppendParameter(query *strings.Builder, p int) {
	var digits [20]byte
	query.Write(strconv.AppendInt(append(digits[:0], '$'), int64(p), 10))
}
