package extension

import (
	"context"
	"database/sql/driver"
	"errors"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqltype"
)

var errPostgresFDWDirectModify = errors.New("stuntgres: postgres_fdw invalid direct modification layout")

type postgresFDWDirectParameter struct {
	number int // One-based local statement parameter, zero for a bound literal.
	typeID sqltype.ID
	cell   catalog.ExternalSQLCell
}

type postgresFDWDirectPlan struct {
	params []postgresFDWDirectParameter
}

func newPostgresFDWDirectModify(request catalog.ForeignRequest, spec catalog.PostgresFDWModifySpec) (*postgresFDWModify, error) {
	direct := spec.Direct
	if (spec.Operation != catalog.ForeignUpdate && spec.Operation != catalog.ForeignDelete) ||
		spec.DoNothing || spec.HasReturning || spec.ReturnCTID || spec.RowByRow || len(spec.ReturnColumns) != 0 {
		return nil, errPostgresFDWDirectModify
	}
	d := postgresFDWDirectDeparser{columns: request.Columns}
	var tagPrefix string
	switch spec.Operation {
	case catalog.ForeignUpdate:
		if len(spec.WriteColumns) == 0 || len(direct.Assignments) != len(spec.WriteColumns) {
			return nil, errPostgresFDWDirectModify
		}
		tagPrefix = "UPDATE "
		d.query.WriteString("UPDATE ")
		d.query.WriteString(postgresFDWRelationName(request))
		d.query.WriteString(" SET ")
		previousSlot := -1
		for i, column := range spec.WriteColumns {
			name, err := postgresFDWModifyColumnName(request, column)
			if err != nil {
				return nil, err
			}
			target := request.Columns[column.Slot]
			value := &direct.Assignments[i]
			if column.Slot <= previousSlot || column.Default || target.TypeModifier != -1 || target.TypeOID != value.Type.TypeOID {
				return nil, errPostgresFDWDirectModify
			}
			previousSlot = column.Slot
			if i != 0 {
				d.query.WriteString(", ")
			}
			d.query.WriteString(name)
			d.query.WriteString(" = ")
			if !d.expression(value) {
				return nil, errPostgresFDWDirectModify
			}
		}
	case catalog.ForeignDelete:
		if len(spec.WriteColumns) != 0 || len(direct.Assignments) != 0 {
			return nil, errPostgresFDWDirectModify
		}
		tagPrefix = "DELETE "
		d.query.WriteString("DELETE FROM ")
		d.query.WriteString(postgresFDWRelationName(request))
	}
	if direct.Predicate != nil {
		d.query.WriteString(" WHERE ")
		if direct.Predicate.Type.TypeOID != uint32(sqltype.Bool) || !d.expression(direct.Predicate) {
			return nil, errPostgresFDWDirectModify
		}
	}
	return &postgresFDWModify{
		operation: spec.Operation, batchSize: 1, tagPrefix: tagPrefix, singleSQL: d.query.String(),
		direct: &postgresFDWDirectPlan{params: d.params},
	}, nil
}

type postgresFDWDirectDeparser struct {
	query   strings.Builder
	columns []catalog.ForeignColumn
	params  []postgresFDWDirectParameter
}

func (d *postgresFDWDirectDeparser) expression(e *catalog.ForeignQueryExpression) bool {
	id := sqltype.ID(e.Type.TypeOID)
	typ := postgresFDWDirectType(id)
	if typ == "" || e.Type.TypeModifier != -1 {
		return false
	}
	args := e.Arguments
	switch e.Kind {
	case "slot":
		if len(args) != 0 || e.Slot < 0 || e.Slot >= len(d.columns) {
			return false
		}
		column := d.columns[e.Slot]
		if column.Attribute <= 0 || column.TypeOID != e.Type.TypeOID || column.TypeModifier != e.Type.TypeModifier {
			return false
		}
		d.query.WriteString(postgresFDWColumnName(column))
	case "literal", "parameter":
		if len(args) != 0 || len(d.params) >= catalog.PostgresFDWParameterLimit {
			return false
		}
		p := postgresFDWDirectParameter{typeID: id}
		if e.Kind == "parameter" {
			if e.Parameter <= 0 {
				return false
			}
			p.number = e.Parameter
		} else {
			cell, ok := postgresFDWDirectLiteral(id, e.Literal)
			if !ok {
				return false
			}
			p.cell = cell
		}
		d.params = append(d.params, p)
		postgresFDWAppendParameter(&d.query, len(d.params))
		d.query.WriteString("::")
		d.query.WriteString(typ)
	case "comparison":
		if len(args) != 2 || id != sqltype.Bool || !catalog.PostgresFDWDirectComparison(e, &args[0], &args[1]) {
			return false
		}
		d.query.WriteByte('(')
		if !d.expression(&args[0]) {
			return false
		}
		if args[0].Type.TypeOID == uint32(sqltype.Text) && args[0].Kind != "collate" {
			d.query.WriteString(` COLLATE pg_catalog."C"`)
		}
		d.query.WriteString(" OPERATOR(pg_catalog.")
		d.query.WriteString(e.Operator) // Checked against the closed operator set above.
		d.query.WriteString(") ")
		if !d.expression(&args[1]) {
			return false
		}
		d.query.WriteByte(')')
	case "and", "or":
		if len(args) != 2 || id != sqltype.Bool || args[0].Type.TypeOID != e.Type.TypeOID || args[1].Type.TypeOID != e.Type.TypeOID {
			return false
		}
		d.query.WriteByte('(')
		if !d.expression(&args[0]) {
			return false
		}
		if e.Kind == "and" {
			d.query.WriteString(" AND ")
		} else {
			d.query.WriteString(" OR ")
		}
		if !d.expression(&args[1]) {
			return false
		}
		d.query.WriteByte(')')
	case "not", "isnull", "isnotnull":
		if len(args) != 1 || id != sqltype.Bool || e.Kind == "not" && args[0].Type.TypeOID != e.Type.TypeOID {
			return false
		}
		d.query.WriteByte('(')
		if e.Kind == "not" {
			d.query.WriteString("NOT ")
		}
		if !d.expression(&args[0]) {
			return false
		}
		switch e.Kind {
		case "isnull":
			d.query.WriteString(" IS NULL")
		case "isnotnull":
			d.query.WriteString(" IS NOT NULL")
		}
		d.query.WriteByte(')')
	case "cast", "collate":
		if len(args) != 1 {
			return false
		}
		from := sqltype.ID(args[0].Type.TypeOID)
		if e.Kind == "cast" {
			if !(from == id || from == sqltype.Int2 && (id == sqltype.Int4 || id == sqltype.Int8) || from == sqltype.Int4 && id == sqltype.Int8) {
				return false
			}
		} else if id != sqltype.Text || from != id || e.Type.CollationOID != 950 {
			return false
		}
		d.query.WriteByte('(')
		if !d.expression(&args[0]) {
			return false
		}
		if e.Kind == "cast" {
			d.query.WriteString("::")
			d.query.WriteString(typ)
		} else {
			d.query.WriteString(` COLLATE pg_catalog."C"`)
		}
		d.query.WriteByte(')')
	default:
		return false
	}
	return true
}

func postgresFDWDirectType(id sqltype.ID) string {
	switch id {
	case sqltype.Bool:
		return "pg_catalog.bool"
	case sqltype.Int2:
		return "pg_catalog.int2"
	case sqltype.Int4:
		return "pg_catalog.int4"
	case sqltype.Int8:
		return "pg_catalog.int8"
	case sqltype.Text:
		return "pg_catalog.text"
	default:
		return ""
	}
}

func postgresFDWDirectLiteral(id sqltype.ID, value driver.Value) (catalog.ExternalSQLCell, bool) {
	if value == nil {
		return catalog.ExternalSQLCell{Null: true}, true
	}
	switch id {
	case sqltype.Text:
		if v, ok := value.(string); ok {
			return catalog.ExternalSQLCell{Text: v}, true
		}
	case sqltype.Bool:
		if v, ok := value.(bool); ok {
			return catalog.ExternalSQLCell{Text: strconv.FormatBool(v)}, true
		}
	case sqltype.Int2, sqltype.Int4, sqltype.Int8:
		if v, ok := value.(int64); ok && (id != sqltype.Int2 || int64(int16(v)) == v) && (id != sqltype.Int4 || int64(int32(v)) == v) {
			return catalog.ExternalSQLCell{Text: strconv.FormatInt(v, 10)}, true
		}
	}
	return catalog.ExternalSQLCell{}, false
}

func (m *postgresFDWModify) bindDirectModify(ctx context.Context, input catalog.PostgresFDWModifyInput, env sqltype.OutputEnvironment) ([]catalog.ExternalSQLCell, error) {
	if len(input.Identity) != 0 || len(input.InsertRows) != 0 || len(input.UpdateRow) != 0 {
		return nil, errPostgresFDWDirectModify
	}
	params := m.resizeParams(len(m.direct.params))
	for i, p := range m.direct.params {
		if p.number == 0 {
			params[i] = p.cell
			continue
		}
		if p.number > len(input.DirectParameters) {
			return nil, errPostgresFDWDirectModify
		}
		value := input.DirectParameters[p.number-1]
		typ := value.Type()
		if typ == nil || typ.ID() != p.typeID || !typ.IsBuiltin() || typ.IsDomain() {
			return nil, errPostgresFDWDirectModify
		}
		cell, err := postgresFDWBindValue(ctx, value, env)
		if err != nil {
			return nil, err
		}
		params[i] = cell
	}
	return params, nil
}
