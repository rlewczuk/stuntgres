package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/sqltype"
)

const dblinkCursorFirstSlot = dblinkNotifyFirstSlot + len(dblinkNotifications)

var dblinkCursorMembers = [...]struct {
	name       string
	signature  catalog.ProcedureSignature
	result     uint32
	returnsSet bool
	rows       float32
}{
	{"dblink_open", "25,25", 25, false, 0},
	{"dblink_open", "25,25,16", 25, false, 0},
	{"dblink_open", "25,25,25", 25, false, 0},
	{"dblink_open", "25,25,25,16", 25, false, 0},
	{"dblink_fetch", "25,23", 2249, true, 1000},
	{"dblink_fetch", "25,23,16", 2249, true, 1000},
	{"dblink_fetch", "25,25,23", 2249, true, 1000},
	{"dblink_fetch", "25,25,23,16", 2249, true, 1000},
	{"dblink_close", "25", 25, false, 0},
	{"dblink_close", "25,16", 25, false, 0},
	{"dblink_close", "25,25", 25, false, 0},
	{"dblink_close", "25,25,16", 25, false, 0},
}

func dblinkCursorDeclaration(returnsSet bool, rows float32) catalog.InstalledRoutineDeclaration {
	return catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: returnsSet, Rows: rows}
}

func ValidateDblinkCursorCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkCursor) error {
	if p == nil || DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink cursor identity")
	}
	name, err := ProcedureInstallationName(v, p)
	if err != nil {
		return err
	}
	if name != call.Operation.Name() || string(p.Signature) != call.Signature() || p.Result != 25 {
		return fmt.Errorf("stuntgres: mismatched dblink cursor declaration")
	}
	if err := call.ValidateArguments(call.Children()); err != nil {
		return err
	}
	for i, child := range call.Children() {
		usage := child.ResultUsage()
		if usage.Type == nil || usage.Type.ID() != call.ArgumentType(i) || !validDblinkQueryUsage(v, usage) {
			return fmt.Errorf("stuntgres: invalid dblink cursor argument descriptor")
		}
	}
	for _, unused := range call.Args[call.Count:] {
		if unused != nil {
			return fmt.Errorf("stuntgres: invalid dblink cursor operand count")
		}
	}
	typ, ok := v.LookupType(sqltype.Text)
	if !ok || call.ResultUsage() != typ.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink cursor result")
	}
	return nil
}

// ValidateDblinkFetchCall accepts a completed FROM shape or the deferred record
// before column-definition completion.
func ValidateDblinkFetchCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkFetch) error {
	if p == nil || DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink_fetch identity")
	}
	name, err := ProcedureInstallationName(v, p)
	if err != nil {
		return err
	}
	if name != "dblink_fetch" || string(p.Signature) != call.Signature() {
		return fmt.Errorf("stuntgres: mismatched dblink_fetch declaration")
	}
	for i, child := range call.Children() {
		if child == nil {
			return fmt.Errorf("stuntgres: missing dblink_fetch argument")
		}
		usage := child.ResultUsage()
		if usage.Type == nil || usage.Type.ID() != call.ArgumentType(i) || !validDblinkQueryUsage(v, usage) {
			return fmt.Errorf("stuntgres: invalid dblink_fetch argument descriptor")
		}
	}
	for _, unused := range call.Args[call.Count:] {
		if unused != nil {
			return fmt.Errorf("stuntgres: invalid dblink_fetch operand count")
		}
	}
	shape := call.Usage.Type
	if shape == nil || shape.ID() != sqltype.Record || shape.Name() != "record" || shape.AssociatedArray() != sqltype.RecordArray || call.Usage != shape.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink_fetch result")
	}
	if shape.IsDeferredRecord() {
		return nil
	}
	width := shape.CompositeLen()
	if !shape.IsComposite() || !shape.Concrete() || width == 0 || width > 1600 {
		return fmt.Errorf("stuntgres: invalid dblink_fetch result shape")
	}
	names := make(map[string]struct{}, width)
	for i := range width {
		member := shape.CompositeMember(i)
		if member.Attribute != int32(i+1) || !validDblinkQueryUsage(v, member.Usage) {
			return fmt.Errorf("stuntgres: invalid dblink_fetch result member")
		}
		if _, exists := names[member.Name]; exists {
			return fmt.Errorf("stuntgres: duplicate dblink_fetch result member")
		}
		names[member.Name] = struct{}{}
	}
	return nil
}
