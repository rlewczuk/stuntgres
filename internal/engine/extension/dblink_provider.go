package extension

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// DblinkProvider installs local constructors, primary-key metadata and remote
// connection, query and notification declarations. Physical transport is a host capability.
type DblinkProvider struct {
	control catalog.ExtensionControl
}

func (p *DblinkProvider) ownsFixedOutputs(d *catalog.Procedure) bool {
	return p.supportsNotifyRoutine(d)
}

func (*DblinkProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if err := validateDblinkTypeOrigin(in.v, in.t); err != nil {
		return typeOriginRejected, err
	}
	return typeOriginAccepted, nil
}

func (p *DblinkProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

var StockDblink = &DblinkProvider{control: catalog.ExtensionControl{Version: "1.2", Superuser: true, Relocatable: true, Comment: new("connect to other PostgreSQL databases from within a database")}}

func (p *DblinkProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (*DblinkProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.2"}}
}
func DblinkProviderOf(p *catalog.Procedure) *DblinkProvider {
	if p == nil {
		return nil
	}
	provider, _ := p.Implementation.(*DblinkProvider)
	return provider
}
func (p *DblinkProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	if p != StockDblink || !currentManifest(v, ext) || ext.Name() != "dblink" || ext.Version != "1.2" || len(ext.Members) != dblinkMemberCount {
		return fmt.Errorf("stuntgres: invalid dblink manifest")
	}
	for slot := range ext.Members {
		if slot == dblinkPkeyTypeSlot || slot == dblinkPkeyArraySlot {
			continue
		}
		member, ok := v.Procedure(ext.Members[slot])
		if !ok || member.Origin == nil || member.Origin.Declaration != slot {
			return fmt.Errorf("stuntgres: missing dblink member")
		}
		if _, err := ProcedureSymbol(v, member); err != nil {
			return err
		}
	}
	for _, slot := range [...]int{dblinkPkeyTypeSlot, dblinkPkeyArraySlot} {
		typ, ok := v.Type(ext.Members[slot])
		if !ok {
			return fmt.Errorf("stuntgres: missing dblink result type")
		}
		if err := ValidateTypeOrigin(v, typ); err != nil {
			return err
		}
	}
	return nil
}
func (p *DblinkProvider) ValidateExtension(v catalog.Read, ext *catalog.Extension) error {
	return ValidateCurrentInstallation(v, ext, p)
}
func (p *DblinkProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func (p *DblinkProvider) ValidateInstalledProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return p.ValidateProcedure(v, proc)
}
func (*DblinkProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockDblink.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	typ, ok := v.Type(ext.Installation.Members[dblinkPkeyTypeSlot])
	if !ok || !catalog.SameInstallation(typ, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed dblink type role")
	}
	return []installedTypeRole{{dblinkPkeyTypeRole, typ}}, nil
}
func (*DblinkProvider) OwnsInstalledArrayRole(v catalog.Read, _ *catalog.Extension, t *catalog.Type, role installedTypeRole) (string, bool, error) {
	if t.Address() != (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(role.Type.Array)}) {
		return "", false, nil
	}
	actual, ok := v.Type(t.Address())
	if !ok || t.SQLType != actual.SQLType {
		return "", false, fmt.Errorf("stuntgres: invalid installed type ownership role")
	}
	return role.Name + "[]", true, nil
}

var dblinkMembers = [...]struct {
	name      string
	signature catalog.ProcedureSignature
}{
	{functions.DblinkDeleteName, functions.DblinkDeleteSignature},
	{functions.DblinkInsertName, functions.DblinkInsertSignature},
	{functions.DblinkUpdateName, functions.DblinkUpdateSignature},
}

func (p *DblinkProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	destination := ext
	candidate := *ext
	ext = &candidate
	ext.Members = make([]ids.ObjectAddress, dblinkMemberCount)
	createProcedure := func(slot int, name string, signature catalog.ProcedureSignature, result ids.OID, declaration catalog.InstalledRoutineDeclaration) error {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oid}
		proc := &catalog.Procedure{
			ObjectAddress: address, ObjectNamespace: ext.TargetNamespace, Extension: ext.Address(), ObjectRevision: revision,
			ObjectName: name, Signature: signature, Owner: owner,
			RoutineKind: catalog.FunctionRoutine, Result: result, Volatility: expr.Volatile, Strict: true,
			Installed: declaration,
			Display:   cDisplay("dblink", name), Implementation: p,
		}
		switch {
		case slot == dblinkErrorSlot:
		case slot >= dblinkCursorFirstSlot:
			proc.Display.Source = dblinkCursorMembers[slot-dblinkCursorFirstSlot].name
			proc.ACL = stage.CreationRoutineACL(owner, ext.TargetNamespace)
		case dblinkNotifySlot(slot):
		case slot >= dblinkExecFirstSlot:
			proc.Display.Source = "dblink_exec"
			proc.ACL = stage.CreationRoutineACL(owner, ext.TargetNamespace)
		case slot >= dblinkAsyncFirstSlot:
			proc.Display.Source = dblinkAsyncMembers[slot-dblinkAsyncFirstSlot].symbol
		case slot >= dblinkQueryFirstSlot:
			proc.Display.Source = dblinkQuerySymbol
		case slot >= dblinkConnectionFirstSlot:
			member := dblinkConnections[slot-dblinkConnectionFirstSlot]
			proc.Strict, proc.SecurityDefiner, proc.Display.Source = member.strict, member.definer, member.symbol
			if member.definer {
				routineACL, err := requireRoutineACLStager(stage)
				if err != nil {
					return err
				}
				proc.ACL, err = routineACL.RoutineCreationACLWithoutPublic(owner, ext.TargetNamespace)
				if err != nil {
					return err
				}
			}
		}
		if err := stageRoutine(stage, proc, ""); err != nil {
			return err
		}
		if proc.SecurityDefiner {
			stage.RecordInitialPrivilege(proc.Address(), 'e', proc.ACL)
		}
		ext.Members[slot] = address
		return nil
	}
	for slot, member := range dblinkMembers {
		if err := createProcedure(slot, member.name, member.signature, 25, catalog.InstalledRoutineDeclaration{Parallel: 'r'}); err != nil {
			return err
		}
	}
	int4, _ := stage.Read().LookupType(sqltype.Int4)
	text, _ := stage.Read().LookupType(sqltype.Text)
	columns := []catalog.Column{
		{Name: "position", Usage: int4.Usage(), Nullable: true, NullabilityKnown: true},
		{Name: "colname", Usage: text.Usage(), Nullable: true, NullabilityKnown: true},
	}
	composite, err := requireCompositeStager(stage)
	if err != nil {
		return err
	}
	typ, array, err := composite.Composite(ext.TargetNamespace, dblinkPkeyTypeRole, owner, columns, ext.Address())
	if err != nil {
		return err
	}
	ext.Members[dblinkPkeyTypeSlot], ext.Members[dblinkPkeyArraySlot] = typ.Address(), array.Address()
	if err := createProcedure(dblinkPkeyProcedureSlot, functions.DblinkGetPkeyName, "25", typ.Address().ObjectID, dblinkPkeyDeclaration()); err != nil {
		return err
	}
	for i, member := range dblinkConnections {
		if err := createProcedure(
			dblinkConnectionFirstSlot+i,
			member.name,
			member.signature,
			ids.OID(member.result),
			catalog.InstalledRoutineDeclaration{Parallel: 'r'},
		); err != nil {
			return err
		}
	}
	for i, signature := range dblinkQuerySignatures {
		if err := createProcedure(dblinkQueryFirstSlot+i, "dblink", signature, 2249, dblinkQueryDeclaration()); err != nil {
			return err
		}
	}
	for i, member := range dblinkAsyncMembers {
		if err := createProcedure(
			dblinkAsyncFirstSlot+i,
			member.name,
			member.signature,
			ids.OID(member.result),
			dblinkAsyncDeclaration(member.returnsSet, member.rows),
		); err != nil {
			return err
		}
	}
	for i, signature := range dblinkExecSignatures {
		if err := createProcedure(
			dblinkExecFirstSlot+i,
			"dblink_exec",
			signature,
			25,
			catalog.InstalledRoutineDeclaration{Parallel: 'r'},
		); err != nil {
			return err
		}
	}
	for i, member := range dblinkNotifications {
		if err := createProcedure(dblinkNotifyFirstSlot+i, functions.DblinkNotifyName, member.signature, 2249, member.declaration); err != nil {
			return err
		}
	}
	for i, member := range dblinkCursorMembers {
		if err := createProcedure(
			dblinkCursorFirstSlot+i,
			member.name,
			member.signature,
			ids.OID(member.result),
			dblinkCursorDeclaration(member.returnsSet, member.rows),
		); err != nil {
			return err
		}
	}
	if err := createProcedure(dblinkErrorSlot, "dblink_error_message", "25", 25, catalog.InstalledRoutineDeclaration{Parallel: 'r'}); err != nil {
		return err
	}
	destination.Members = ext.Members
	return nil
}
func ValidateDblinkIdentity(v catalog.Read, p *catalog.Procedure, ref ids.ObjectRef) error {
	current, ok := v.Procedure(ref.Address)
	if v.CatalogOwner() == nil ||
		!ok ||
		p == nil ||
		current != p ||
		ref.Domain() != v.CatalogOwner().Domain ||
		ref.Epoch != v.Epoch() ||
		DblinkProviderOf(p) != StockDblink {
		return fmt.Errorf("stuntgres: invalid stored dblink identity")
	}
	return StockDblink.ValidateProcedure(v, p)
}
func ValidateDblinkBuildSQLDeleteCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkBuildSQLDelete) error {
	if p == nil || DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink constructor identity")
	}
	symbol, err := ProcedureSymbol(v, p)
	if err != nil {
		return err
	}
	if symbol != functions.DblinkDeleteName || p.Signature != functions.DblinkDeleteSignature {
		return fmt.Errorf("stuntgres: mismatched dblink constructor")
	}
	if err := call.ValidateArguments(call.Args[:]); err != nil {
		return err
	}
	typ, ok := v.LookupType(sqltype.Text)
	if !ok || call.ResultUsage() != typ.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink constructor result")
	}
	return nil
}

func ValidateDblinkBuildSQLInsertCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkBuildSQLInsert) error {
	if p == nil || DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink constructor identity")
	}
	symbol, err := ProcedureSymbol(v, p)
	if err != nil {
		return err
	}
	if symbol != functions.DblinkInsertName || p.Signature != functions.DblinkInsertSignature {
		return fmt.Errorf("stuntgres: mismatched dblink constructor")
	}
	if err := call.ValidateArguments(call.Args[:]); err != nil {
		return err
	}
	typ, ok := v.LookupType(sqltype.Text)
	if !ok || call.ResultUsage() != typ.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink constructor result")
	}
	return nil
}

func ValidateDblinkBuildSQLUpdateCall(v catalog.Read, p *catalog.Procedure, call functions.DblinkBuildSQLUpdate) error {
	if p == nil || DblinkProviderOf(p) != StockDblink || call.RoutineReference != p {
		return fmt.Errorf("stuntgres: invalid dblink constructor identity")
	}
	symbol, err := ProcedureSymbol(v, p)
	if err != nil {
		return err
	}
	if symbol != functions.DblinkUpdateName || p.Signature != functions.DblinkUpdateSignature {
		return fmt.Errorf("stuntgres: mismatched dblink constructor")
	}
	if err := call.ValidateArguments(call.Args[:]); err != nil {
		return err
	}
	typ, ok := v.LookupType(sqltype.Text)
	if !ok || call.ResultUsage() != typ.Usage() {
		return fmt.Errorf("stuntgres: invalid dblink constructor result")
	}
	return nil
}

func (*DblinkProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = dblinkMemberCount
	declaration := catalog.InstalledRoutineDeclaration{Parallel: 'r'}
	if in.slot < len(dblinkMembers) {
		member := dblinkMembers[in.slot]
		id.name, id.signature, id.result = member.name, member.signature, 25
	} else if in.slot == dblinkPkeyProcedureSlot && len(in.ext.Members) == dblinkMemberCount {
		id.name, id.signature, id.result = functions.DblinkGetPkeyName, "25", in.ext.Members[dblinkPkeyTypeSlot].ObjectID
		typ, exists := in.v.Type(in.ext.Members[dblinkPkeyTypeSlot])
		if !exists || ValidateTypeOrigin(in.v, typ) != nil {
			return id, false
		}
		declaration = dblinkPkeyDeclaration()
	} else if in.slot >= dblinkConnectionFirstSlot && in.slot < dblinkQueryFirstSlot {
		member := dblinkConnections[in.slot-dblinkConnectionFirstSlot]
		id.name, id.sqlName, id.signature, id.result, id.strict = member.symbol, member.name, member.signature, ids.OID(member.result), member.strict
	} else if in.slot >= dblinkQueryFirstSlot && in.slot < dblinkAsyncFirstSlot {
		id.name, id.sqlName, id.signature, id.result = dblinkQuerySymbol, "dblink", dblinkQuerySignatures[in.slot-dblinkQueryFirstSlot], 2249
		declaration = dblinkQueryDeclaration()
	} else if in.slot >= dblinkAsyncFirstSlot && in.slot < dblinkExecFirstSlot {
		member := dblinkAsyncMembers[in.slot-dblinkAsyncFirstSlot]
		id.name, id.sqlName, id.signature, id.result = member.symbol, member.name, member.signature, ids.OID(member.result)
		declaration = dblinkAsyncDeclaration(member.returnsSet, member.rows)
	} else if in.slot >= dblinkExecFirstSlot && in.slot < dblinkNotifyFirstSlot {
		id.name, id.sqlName, id.signature, id.result = "dblink_exec", "dblink_exec", dblinkExecSignatures[in.slot-dblinkExecFirstSlot], 25
	} else if dblinkNotifySlot(in.slot) {
		member := dblinkNotifications[in.slot-dblinkNotifyFirstSlot]
		id.name, id.signature, id.result = functions.DblinkNotifyName, member.signature, 2249
		declaration = member.declaration
	} else if in.slot >= dblinkCursorFirstSlot && in.slot < dblinkErrorSlot {
		member := dblinkCursorMembers[in.slot-dblinkCursorFirstSlot]
		id.name, id.sqlName, id.signature, id.result = member.name, member.name, member.signature, ids.OID(member.result)
		declaration = dblinkCursorDeclaration(member.returnsSet, member.rows)
	} else if in.slot == dblinkErrorSlot {
		id.name, id.sqlName, id.signature, id.result = "dblink_error_message", "dblink_error_message", "25", 25
	} else {
		return id, false
	}
	id.volatility = expr.Volatile
	if in.ext.Provider != "dblink" ||
		in.ext.Version != "1.2" ||
		in.p.Host != nil ||
		in.p.HostHandler != nil ||
		in.p.HostConversion != nil ||
		in.p.Installed != declaration ||
		in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/dblink", HasBinary: true}) {
		return id, false
	}
	return id, true
}
