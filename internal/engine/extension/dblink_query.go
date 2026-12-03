package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const dblinkQueryFirstSlot = dblinkConnectionFirstSlot + len(dblinkConnections)
const dblinkQuerySymbol = "dblink_record"

var dblinkQuerySignatures = [...]catalog.ProcedureSignature{"25,25", "25,25,16", "25", "25,16"}

func dblinkQueryDeclaration() catalog.InstalledRoutineDeclaration {
	return catalog.InstalledRoutineDeclaration{Parallel: 'r', ReturnsSet: true, Rows: 1000}
}

// SupportsRoutineEnvironment classifies installed bodies that enter the shared
// routine environment. The current declaration still needs origin validation.
func (p *DblinkProvider) SupportsRoutineEnvironment(d *catalog.Procedure) bool {
	return p == StockDblink && d != nil && d.Implementation == p &&
		d.Origin.Valid(d.Address()) && d.Origin.Installation.Implementation == p &&
		d.Origin.Declaration >= dblinkConnectionFirstSlot && d.Origin.Declaration < dblinkMemberCount
}

// ValidateDblinkQueryCall accepts a completed FROM shape or the deferred record of
// a call without column definitions, whose result decides its own row type.
func ValidateDblinkQueryCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkQuery) error {
	if DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink query identity")
	}
	name, err := ProcedureInstallationName(v, p)
	if err != nil {
		return err
	}
	if name != "dblink" || string(p.Signature) != call.Signature() {
		return fmt.Errorf("stuntgres: mismatched dblink query declaration")
	}
	hasFailureFlag := p.Signature == "25,16" || p.Signature == "25,25,16"
	for i, child := range call.Children() {
		if child == nil {
			return fmt.Errorf("stuntgres: missing dblink query argument")
		}
		id := sqltype.Text
		if hasFailureFlag && i == call.Count-1 {
			id = sqltype.Bool
		}
		usage := child.ResultUsage()
		if usage.Type == nil || usage.Type.ID() != id || !validDblinkQueryUsage(v, usage) {
			return fmt.Errorf("stuntgres: invalid dblink query argument descriptor")
		}
	}
	for _, unused := range call.Args[call.Count:] {
		if unused != nil {
			return fmt.Errorf("stuntgres: invalid dblink query operand count")
		}
	}
	shape := call.Usage.Type
	if shape == nil || shape.ID() != sqltype.Record || shape.Name() != "record" || shape.AssociatedArray() != sqltype.RecordArray || call.Usage != shape.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink query result")
	}
	if shape.IsDeferredRecord() {
		return nil
	}
	width := shape.CompositeLen()
	if !shape.IsComposite() || !shape.Concrete() || width == 0 || width > 1600 {
		return fmt.Errorf("stuntgres: invalid dblink query result shape")
	}
	names := make(map[string]struct{}, width)
	for i := range width {
		member := shape.CompositeMember(i)
		if member.Attribute != int32(i+1) || !validDblinkQueryUsage(v, member.Usage) {
			return fmt.Errorf("stuntgres: invalid dblink query result member")
		}
		if _, exists := names[member.Name]; exists {
			return fmt.Errorf("stuntgres: duplicate dblink query result member")
		}
		names[member.Name] = struct{}{}
	}
	return nil
}

func validDblinkQueryUsage(v catalog.Read, usage sqltype.Usage) bool {
	if !usage.Valid() {
		return false
	}
	typ := usage.Type
	if typ.IsDeferredRecord() {
		return usage == typ.Usage()
	}
	if sqltype.IsPseudo(typ.ID()) {
		return false
	}
	current, ok := v.LookupType(typ.ID())
	if !ok || current != typ {
		return false
	}
	if c := usage.Collation; c.ID != 0 {
		collation, ok := v.Collation(ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(c.ID)})
		if !ok {
			return false
		}
		ref, err := collation.Usage()
		return err == nil && c == ref
	}
	return true
}
