package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const dblinkNotifyFirstSlot = dblinkExecFirstSlot + len(dblinkExecSignatures)

var dblinkNotifications = [...]struct {
	signature   catalog.ProcedureSignature
	declaration catalog.InstalledRoutineDeclaration
}{
	{"", catalog.InstalledRoutineDeclaration{
		Parallel: 'r', ReturnsSet: true, Rows: 1000,
		Outputs: catalog.NewRoutineOutputs([]ids.OID{25, 23, 25}, "notify_name", "be_pid", "extra"),
	}},
	{"25", catalog.InstalledRoutineDeclaration{
		Parallel: 'r', ReturnsSet: true, Rows: 1000, ArgumentNames: [4]string{"conname"},
		Outputs: catalog.NewRoutineOutputs([]ids.OID{25, 23, 25}, "conname", "notify_name", "be_pid", "extra"),
	}},
}

func dblinkNotifySlot(slot int) bool {
	return slot >= dblinkNotifyFirstSlot && slot < dblinkNotifyFirstSlot+len(dblinkNotifications)
}

func (p *DblinkProvider) supportsNotifyRoutine(d *catalog.Procedure) bool {
	return p.SupportsRoutineEnvironment(d) && dblinkNotifySlot(d.Origin.Declaration)
}

func ValidateDblinkNotifyCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkNotify) error {
	if !StockDblink.supportsNotifyRoutine(p) || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink_get_notify identity")
	}
	if err := StockDblink.ValidateProcedure(v, p); err != nil {
		return err
	}
	if string(p.Signature) != call.Signature() {
		return fmt.Errorf("stuntgres: mismatched dblink_get_notify declaration")
	}
	if err := call.ValidateArguments(call.Children()); err != nil {
		return err
	}
	shape, outputs := call.Usage.Type, p.Installed.Outputs
	if shape == nil || shape.ID() != 2249 || !shape.IsComposite() || call.Usage != shape.Usage() || shape.CompositeLen() != outputs.Len() {
		return fmt.Errorf("stuntgres: invalid dblink_get_notify record")
	}
	for i := range outputs.Len() {
		field := shape.CompositeMember(i)
		typ, ok := v.LookupType(sqltype.ID(outputs.Type(i)))
		if !ok || field.Attribute != int32(i+1) || field.Name != outputs.Name(outputs.Inputs()+i) || field.Usage != typ.Usage() {
			return fmt.Errorf("stuntgres: invalid dblink_get_notify OUT field")
		}
	}
	return nil
}
