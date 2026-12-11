package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const dblinkAsyncFirstSlot = dblinkQueryFirstSlot + len(dblinkQuerySignatures)

var dblinkAsyncMembers = [...]struct {
	name, symbol string
	signature    catalog.ProcedureSignature
	result       uint32
	returnsSet   bool
	rows         float32
}{
	{"dblink_send_query", "dblink_send_query", "25,25", 23, false, 0},
	{"dblink_is_busy", "dblink_is_busy", "25", 23, false, 0},
	{"dblink_get_result", "dblink_get_result", "25", 2249, true, 1000},
	{"dblink_get_result", "dblink_get_result", "25,16", 2249, true, 1000},
	{"dblink_cancel_query", "dblink_cancel_query", "25", 25, false, 0},
}

func dblinkAsyncDeclaration(returnsSet bool, rows float32) catalog.InstalledRoutineDeclaration {
	return catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: returnsSet, Rows: rows}
}

func ValidateDblinkAsyncCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkAsync) error {
	if p == nil || DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink async identity")
	}
	name, err := ProcedureInstallationName(v, p)
	if err != nil {
		return err
	}
	if name != call.Operation.Name() || string(p.Signature) != call.Signature() || p.Result != ids.OID(call.ResultOID()) {
		return fmt.Errorf("stuntgres: mismatched dblink async declaration")
	}
	if err := call.ValidateArguments(call.Children()); err != nil {
		return err
	}
	typ, ok := v.LookupType(sqltype.ID(p.Result))
	if !ok || call.ResultUsage() != typ.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink async result")
	}
	return nil
}

// ValidateDblinkGetResultCall accepts a completed FROM shape or the deferred
// record of a call without column definitions, whose result decides its row type.
func ValidateDblinkGetResultCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkGetResult) error {
	if DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink_get_result identity")
	}
	name, err := ProcedureInstallationName(v, p)
	if err != nil {
		return err
	}
	if name != "dblink_get_result" || string(p.Signature) != call.Signature() {
		return fmt.Errorf("stuntgres: mismatched dblink_get_result declaration")
	}
	hasFailureFlag := p.Signature == "25,16"
	for i, child := range call.Children() {
		if child == nil {
			return fmt.Errorf("stuntgres: missing dblink_get_result argument")
		}
		id := sqltype.Text
		if hasFailureFlag && i == call.Count-1 {
			id = sqltype.Bool
		}
		usage := child.ResultUsage()
		if usage.Type == nil || usage.Type.ID() != id || !validDblinkQueryUsage(v, usage) {
			return fmt.Errorf("stuntgres: invalid dblink_get_result argument descriptor")
		}
	}
	for _, unused := range call.Args[call.Count:] {
		if unused != nil {
			return fmt.Errorf("stuntgres: invalid dblink_get_result operand count")
		}
	}
	shape := call.Usage.Type
	if shape == nil || shape.ID() != sqltype.Record || shape.Name() != "record" || shape.AssociatedArray() != sqltype.RecordArray || call.Usage != shape.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink_get_result result")
	}
	if shape.IsDeferredRecord() {
		return nil
	}
	width := shape.CompositeLen()
	if !shape.IsComposite() || !shape.Concrete() || width == 0 || width > 1600 {
		return fmt.Errorf("stuntgres: invalid dblink_get_result result shape")
	}
	names := make(map[string]struct{}, width)
	for i := range width {
		member := shape.CompositeMember(i)
		if member.Attribute != int32(i+1) || !validDblinkQueryUsage(v, member.Usage) {
			return fmt.Errorf("stuntgres: invalid dblink_get_result result member")
		}
		if _, exists := names[member.Name]; exists {
			return fmt.Errorf("stuntgres: duplicate dblink_get_result result member")
		}
		names[member.Name] = struct{}{}
	}
	return nil
}
