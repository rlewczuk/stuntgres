package extension

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	intarrayQueryEstimatorName    = "_int_matchsel"
	intarrayQueryEstimatorArgs    = catalog.ProcedureSignature("2281,26,2281,23")
	intarrayQueryEstimatorContext = "SQL statement \"CREATE FUNCTION _int_matchsel(internal, oid, internal, integer)\nRETURNS float8\nAS '$libdir/_int'\nLANGUAGE C STRICT STABLE PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 51"
	intarrayQueryComment          = "boolean operation with array"
	intarrayQueryJoinEstimator    = 1303 // pg_catalog.contjoinsel
)

var intarrayQueryRecipes = [...]struct {
	name, operator                    string
	procedureContext, operatorContext string
}{
	{
		"boolop", "@@",
		"SQL statement \"CREATE FUNCTION boolop(_int4, query_int)\nRETURNS bool\nAS '$libdir/_int'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 37",
		"SQL statement \"CREATE OPERATOR @@ (\n\tLEFTARG = _int4,\n\tRIGHTARG = query_int,\n\tPROCEDURE = boolop,\n\tCOMMUTATOR = '~~',\n\tRESTRICT = _int_matchsel,\n\tJOIN = contjoinsel\n)\"\nextension script file \"intarray--1.2.sql\", near line 60",
	},
	{
		"rboolop", "~~",
		"SQL statement \"CREATE FUNCTION rboolop(query_int, _int4)\nRETURNS bool\nAS '$libdir/_int'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 44",
		"SQL statement \"CREATE OPERATOR ~~ (\n\tLEFTARG = query_int,\n\tRIGHTARG = _int4,\n\tPROCEDURE = rboolop,\n\tCOMMUTATOR = '@@',\n\tRESTRICT = _int_matchsel,\n\tJOIN = contjoinsel\n)\"\nextension script file \"intarray--1.2.sql\", near line 69",
	},
}

// IntarrayQueryProcedureSymbol returns the released backing symbol of a predicate.
func IntarrayQueryProcedureSymbol(operation sqltype.IntarrayQueryOperation) string {
	if uint(operation) >= uint(len(intarrayQueryRecipes)) {
		return ""
	}
	return intarrayQueryRecipes[operation].name
}

// IntarrayQueryProcedure authenticates an executable predicate, not its SQL name.
// The restriction estimator has catalog identity but no predicate ABI.
func IntarrayQueryProcedure(v catalog.Read, p *catalog.Procedure) (sqltype.IntarrayQueryOperation, bool) {
	if p == nil || p.Implementation != StockIntarray || p.Origin == nil {
		return 0, false
	}
	slot := p.Origin.Declaration
	if slot < IntarrayQueryProcedureStart || slot >= IntarrayQueryEstimatorSlot {
		return 0, false
	}
	if _, err := ProcedureSymbol(v, p); err != nil {
		return 0, false
	}
	return sqltype.IntarrayQueryOperation(slot - IntarrayQueryProcedureStart), true
}

func intarrayQueryOperands(i int, query ids.OID) (ids.OID, ids.OID) {
	if i == int(sqltype.IntarrayQueryReverse) {
		return query, 1007
	}
	return 1007, query
}

func appendIntarrayQuerySignature(dst []byte, i int, query ids.OID) []byte {
	left, right := intarrayQueryOperands(i, query)
	dst = strconv.AppendUint(dst, uint64(left), 10)
	return strconv.AppendUint(append(dst, ','), uint64(right), 10)
}

func intarrayQueryProcedureIdentity(in identityInput, id procedureIdentity) (procedureIdentity, bool) {
	canonical := in.ext.Declarations[in.slot].(*catalog.Procedure)
	if in.slot == IntarrayQueryEstimatorSlot {
		id.name, id.signature, id.result, id.volatility = intarrayQueryEstimatorName, intarrayQueryEstimatorArgs, 701, expr.Stable
		return id, canonical.Signature == id.signature
	}
	address := in.ext.Members[0]
	base, ok := in.v.Type(address)
	if !ok || base.SQLType == nil || base.Address() != address || !base.SQLType.IsQueryInt() ||
		!catalog.SameInstallation(base, in.ext) || base.Origin.Declaration != 0 ||
		ValidateProviderHeader(in.v, base, ids.TypeClassID) != nil {
		return id, false
	}
	i := in.slot - IntarrayQueryProcedureStart
	var scratch [21]byte // two decimal OIDs and the comma
	signature := appendIntarrayQuerySignature(scratch[:0], i, address.ObjectID)
	if canonical.Signature != catalog.ProcedureSignature(signature) {
		return id, false
	}
	id.name, id.signature, id.result = intarrayQueryRecipes[i].name, canonical.Signature, 16
	return id, true
}

func (p *intarrayProvider) stageQuery(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	query := ext.Members[0].ObjectID // assigned and staged by the base-type declaration
	for slot := IntarrayQueryProcedureStart; slot <= IntarrayQueryEstimatorSlot; slot++ {
		name, signature, result, volatility, comment, collision := intarrayQueryEstimatorName, intarrayQueryEstimatorArgs, ids.OID(701), expr.Stable, "", intarrayQueryEstimatorContext
		if slot < IntarrayQueryEstimatorSlot {
			i := slot - IntarrayQueryProcedureStart
			recipe := intarrayQueryRecipes[i]
			var scratch [21]byte
			name = recipe.name
			signature = catalog.ProcedureSignature(appendIntarrayQuerySignature(scratch[:0], i, query))
			result, volatility, comment, collision = 16, expr.Immutable, intarrayQueryComment, recipe.procedureContext
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		proc := &catalog.Procedure{
			ObjectAddress:   ext.Members[slot],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      name,
			Signature:       signature,
			RoutineKind:     catalog.FunctionRoutine,
			Owner:           owner,
			Result:          result,
			Volatility:      volatility,
			Strict:          true,
			Installed:       catalog.InstalledRoutineDeclaration{Parallel: 's'},
			Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: name, Binary: "$libdir/_int", HasBinary: true},
			Comment:         comment,
			Implementation:  p,
		}
		if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
			return &sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42723",
				Message: fmt.Sprintf(`function "%s" already exists with same argument types`, name),
				Context: collision,
			}
		}
		proc.ACL = stage.CreationRoutineACL(owner, ext.TargetNamespace)
		if err := stage.Create(proc); err != nil {
			return err
		}
	}
	for i, recipe := range intarrayQueryRecipes {
		left, right := intarrayQueryOperands(i, query)
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		op := &catalog.Operator{
			ObjectAddress:   ext.Members[IntarrayQueryOperatorStart+i],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      recipe.operator,
			Owner:           owner,
			Left:            left,
			Right:           right,
			Result:          16,
			Function:        ext.Members[IntarrayQueryProcedureStart+i].ObjectID,
			Commutator:      ext.Members[IntarrayQueryOperatorStart+(i^1)].ObjectID,
			Restriction:     ext.Members[IntarrayQueryEstimatorSlot].ObjectID,
			Join:            intarrayQueryJoinEstimator,
		}
		if stage.LookupName(catalog.DescriptorNameKey(op)) != (ids.ObjectAddress{}) {
			return &sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42723",
				Message: fmt.Sprintf("operator %s already exists", recipe.operator),
				Context: recipe.operatorContext,
			}
		}
		if err := stage.Create(op); err != nil {
			return err
		}
	}
	return nil
}

func (p *intarrayProvider) validateQuery(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid intarray query manifest") }
	for slot := IntarrayQueryProcedureStart; slot <= IntarrayQueryEstimatorSlot; slot++ {
		address := ext.Members[slot]
		proc, ok := v.Procedure(address)
		if !ok || address.ClassID != ids.ProcedureClassID || proc.Origin == nil ||
			proc.Origin.Installation != ext.Installation || proc.Origin.Declaration != slot {
			return invalid()
		}
		symbol, err := ProcedureSymbol(v, proc)
		if err != nil {
			return err
		}
		if ext.Installation.Declarations[slot].Name() != symbol {
			return invalid()
		}
	}
	query := ext.Members[0].ObjectID // validated by the enclosing recipe
	for i, recipe := range intarrayQueryRecipes {
		slot := IntarrayQueryOperatorStart + i
		address := ext.Members[slot]
		op, ok := v.Operator(address)
		left, right := intarrayQueryOperands(i, query)
		if !ok || address.ClassID != ids.OperatorClassID || op.Origin == nil ||
			op.Origin.Installation != ext.Installation || op.Origin.Declaration != slot ||
			ext.Installation.Declarations[slot].Name() != recipe.operator ||
			op.Left != left || op.Right != right || op.Result != 16 ||
			op.Function != ext.Members[IntarrayQueryProcedureStart+i].ObjectID ||
			op.Commutator != ext.Members[IntarrayQueryOperatorStart+(i^1)].ObjectID ||
			op.Restriction != ext.Members[IntarrayQueryEstimatorSlot].ObjectID ||
			op.Join != intarrayQueryJoinEstimator || op.Negator != 0 || op.Hash || op.Merge {
			return invalid()
		}
		if err := ValidateProviderHeader(v, op, ids.OperatorClassID); err != nil {
			return err
		}
		if err := catalog.ValidateInstalledClassOrigin(v, op); err != nil {
			return err
		}
	}
	return nil
}
