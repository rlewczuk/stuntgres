package routine

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func btreeGiSTScalarInput(symbol string) (sqltype.ID, sqltype.ID, catalog.ProcedureSignature) {
	switch symbol {
	case "int2_dist":
		return sqltype.Int2, sqltype.Int2, "21,21"
	case "int4_dist":
		return sqltype.Int4, sqltype.Int4, "23,23"
	case "int8_dist":
		return sqltype.Int8, sqltype.Int8, "20,20"
	case "float4_dist":
		return sqltype.Float4, sqltype.Float4, "700,700"
	case "float8_dist":
		return sqltype.Float8, sqltype.Float8, "701,701"
	case "cash_dist":
		return sqltype.Money, sqltype.Money, "790,790"
	case "date_dist":
		return sqltype.Date, sqltype.Int4, "1082,1082"
	case "time_dist":
		return sqltype.Time, sqltype.Interval, "1083,1083"
	case "ts_dist":
		return sqltype.Timestamp, sqltype.Interval, "1114,1114"
	case "tstz_dist":
		return sqltype.Timestamptz, sqltype.Interval, "1184,1184"
	case "interval_dist":
		return sqltype.Interval, sqltype.Interval, "1186,1186"
	case "oid_dist":
		return sqltype.Oid, sqltype.Oid, "26,26"
	case "gist_translate_cmptype_btree":
		return sqltype.Int4, sqltype.Int2, "23"
	default:
		return 0, 0, ""
	}
}

// BtreeGiSTScalarSymbol is a name-discovery hint, not an invocation check.
func BtreeGiSTScalarSymbol(name string) bool {
	switch name {
	case "gbtreekey2_in", "gbtreekey2_out", "gbtreekey4_in", "gbtreekey4_out", "gbtreekey8_in", "gbtreekey8_out",
		"gbtreekey16_in", "gbtreekey16_out", "gbtreekey32_in", "gbtreekey32_out", "gbtreekey_var_in", "gbtreekey_var_out":
		return true
	default:
		input, _, _ := btreeGiSTScalarInput(name)
		return input != 0
	}
}

// BtreeGiSTScalarSignature describes one authentic SQL-callable declaration,
// excluding the INTERNAL callbacks used by the access method itself.
type BtreeGiSTScalarSignature struct {
	Input, Result *sqltype.Descriptor
	Symbol        string
	Arity         int
}

func ResolveBtreeGiSTScalar(view catalog.Read, p *catalog.Procedure) (BtreeGiSTScalarSignature, error) {
	invalid := func() (BtreeGiSTScalarSignature, error) {
		return BtreeGiSTScalarSignature{}, fmt.Errorf("stuntgres: invalid installed btree_gist scalar declaration")
	}
	if p == nil || p.Implementation != extension.StockBtreeGiST || p.RoutineKind != catalog.FunctionRoutine || !p.Strict {
		return invalid()
	}
	symbol, err := extension.ProcedureSymbol(view, p)
	if err != nil {
		return BtreeGiSTScalarSignature{}, err
	}
	if symbol == "gbtreekey_in" || symbol == "gbtreekey_out" {
		const cstring sqltype.ID = sqltype.CString
		keyID := sqltype.ID(p.Result)
		if symbol == "gbtreekey_out" {
			oid, err := strconv.ParseUint(string(p.Signature), 10, 32)
			if err != nil {
				return invalid()
			}
			keyID = sqltype.ID(oid)
		}
		key, ok := view.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(keyID)})
		if !ok || !key.SQLType.IsGiSTStorageKey() || !catalog.SameInstallation(key, p.Origin.Installation) {
			return invalid()
		}
		if err := extension.ValidateTypeOrigin(view, key); err != nil {
			return BtreeGiSTScalarSignature{}, err
		}
		carrier, ok := view.LookupType(cstring)
		if !ok {
			return invalid()
		}
		if symbol == "gbtreekey_in" {
			return BtreeGiSTScalarSignature{Input: carrier, Result: key.SQLType, Symbol: symbol, Arity: 1}, nil
		}
		return BtreeGiSTScalarSignature{Input: key.SQLType, Result: carrier, Symbol: symbol, Arity: 1}, nil
	}
	input, result, signature := btreeGiSTScalarInput(symbol)
	arity := 2
	if symbol == "gist_translate_cmptype_btree" {
		arity = 1
	}
	if input == 0 || p.Signature != signature || p.Result != ids.OID(result) {
		return invalid()
	}
	in, inOK := view.LookupType(input)
	out, outOK := view.LookupType(result)
	if !inOK || !outOK || in == nil || out == nil {
		return invalid()
	}
	return BtreeGiSTScalarSignature{Input: in, Result: out, Symbol: symbol, Arity: arity}, nil
}

func (s BtreeGiSTScalarSignature) ValidateOperands(result sqltype.Usage, args [2]expr.Expr) error {
	if result != s.Result.Usage() || args[0] == nil || args[0].ResultUsage().Type != s.Input ||
		s.Arity == 1 && args[1] != nil || s.Arity == 2 && (args[1] == nil || args[1].ResultUsage().Type != s.Input) {
		return fmt.Errorf("stuntgres: invalid installed btree_gist scalar operands")
	}
	return nil
}

// ValidateBtreeGiSTScalarCall checks the current declaration without replacing
// the captured carrier. The caller owns epoch/consumer checks on the reference.
func ValidateBtreeGiSTScalarCall(view catalog.Read, ref ids.ObjectRef, captured *catalog.Procedure, result sqltype.Usage, args [2]expr.Expr) (*catalog.Procedure, BtreeGiSTScalarSignature, error) {
	if captured == nil || ref.Address != captured.Address() || ref.Address.SubID != 0 ||
		view.CatalogOwner() == nil || ref.Domain() != view.CatalogOwner().Domain {
		return nil, BtreeGiSTScalarSignature{}, fmt.Errorf("stuntgres: invalid installed btree_gist scalar reference")
	}
	current, err := ValidateStoredRoutineDescriptor(view, captured)
	if err != nil {
		return nil, BtreeGiSTScalarSignature{}, err
	}
	signature, err := ResolveBtreeGiSTScalar(view, current)
	if err == nil {
		err = signature.ValidateOperands(result, args)
	}
	return current, signature, err
}
