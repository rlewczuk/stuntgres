package catalog

import (
	"context"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// PostgresFDWParameterLimit is the maximum bind count of one remote command.
const PostgresFDWParameterLimit = 65535

// PostgresFDWModifyColumn maps a physical attribute to its executor slot.
type PostgresFDWModifyColumn struct {
	Attribute int32
	Slot      int
	Default   bool // write uses SQL DEFAULT; false for a returned attribute
}

// PostgresFDWModifySpec is the finalized, read-only stock write layout.
type PostgresFDWModifySpec struct {
	Operation                                     ForeignModifyOperation
	WriteColumns, ReturnColumns                   []PostgresFDWModifyColumn
	DoNothing, HasReturning, ReturnCTID, RowByRow bool
	Direct                                        *PostgresFDWDirectModify
}

// PostgresFDWDirectModify describes a target-only UPDATE or DELETE without a
// local row frame or a returned tuple. Assignments align with WriteColumns for
// UPDATE and are empty for DELETE.
type PostgresFDWDirectModify struct {
	Assignments []ForeignQueryExpression
	Predicate   *ForeignQueryExpression
}

// PostgresFDWDirectComparison verifies that the authorized routine is exactly
// the pg_catalog operator implementation the direct SQL expression will use.
func PostgresFDWDirectComparison(e, left, right *ForeignQueryExpression) bool {
	if e.Namespace != "pg_catalog" {
		return false
	}
	var op string
	switch e.Operator {
	case "=":
		op = "eq"
	case "<>":
		op = "ne"
	case "<":
		op = "lt"
	case ">":
		op = "gt"
	case "<=":
		op = "le"
	case ">=":
		op = "ge"
	default:
		return false
	}
	routine, ok := BuiltinRoutineIdentityByOID(ids.OID(e.RoutineOID))
	if !ok || routine.Namespace != ids.PGCatalogNamespaceOID || routine.Name != e.RoutineName {
		return false
	}
	a, b := sqltype.ID(left.Type.TypeOID), sqltype.ID(right.Type.TypeOID)
	switch {
	case a == sqltype.Bool && b == sqltype.Bool:
		return routine.Name == "bool"+op
	case a == sqltype.Text && b == sqltype.Text:
		if left.Type.CollationOID != 950 || right.Type.CollationOID != 950 {
			return false
		}
		if op == "eq" || op == "ne" {
			return routine.Name == "text"+op
		}
		return routine.Name == "text_"+op
	default:
		x, y := postgresFDWDirectIntegerWidth(a), postgresFDWDirectIntegerWidth(b)
		if x == "" || y == "" {
			return false
		}
		if x == y {
			return routine.Name == "int"+x+op
		}
		return routine.Name == "int"+x+y+op
	}
}

func postgresFDWDirectIntegerWidth(id sqltype.ID) string {
	switch id {
	case sqltype.Int2:
		return "2"
	case sqltype.Int4:
		return "4"
	case sqltype.Int8:
		return "8"
	default:
		return ""
	}
}

type PostgresFDWModifyProvider interface {
	BeginPostgresFDWModify(context.Context, ForeignRequest, PostgresFDWModifySpec) (PostgresFDWModification, error)
}

type PostgresFDWModification interface {
	InsertBatchSize() int
	ExecPostgresFDWModify(context.Context, PostgresFDWModifyInput, sqltype.OutputEnvironment) (PostgresFDWModifyResult, error)
}

// A provider may borrow the typed inputs only for the duration of the call.
type PostgresFDWModifyInput struct {
	Identity         ForeignRowIdentity // Rowwise UPDATE/DELETE only; the original one-element ctid.
	InsertRows       [][]sqltype.Value  // INSERT only; one or more existing typed proposals.
	UpdateRow        []sqltype.Value    // Rowwise UPDATE only; one existing typed proposal.
	DirectParameters []sqltype.Value    // Direct UPDATE only; the current statement parameters.
}

type PostgresFDWModifyResult struct {
	Affected int64
	Values   ForeignRow // sparse, in ReturnColumns order, only for one affected row with demand
	CTID     string     // endpoint-returned ctid when spec.ReturnCTID is set and Affected == 1
}
