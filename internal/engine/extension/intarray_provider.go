package extension

import (
	"fmt"
	"strconv"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type intarrayProvider struct {
	defaultOwnerImportPolicy
	control catalog.ExtensionControl
}

func (*intarrayProvider) stockOwnerImport(state *ownerImportState) bool {
	return state.implementation == StockIntarray && state.record.Name == "intarray" && state.record.Version == StockIntarray.control.Version
}

func (p *intarrayProvider) validDeclarationCount(state *ownerImportState, count int) bool {
	return p.stockOwnerImport(state) && ValidIntarrayMemberCount(count)
}

func (p *intarrayProvider) validPresentExtension(state *ownerImportState) bool {
	return !p.stockOwnerImport(state) || state.ext.Installation.Valid()
}

func (p *intarrayProvider) prepareRecord(state *ownerImportState) bool {
	if !p.stockOwnerImport(state) {
		return true
	}
	state.legacy = state.record.Declarations == 0
	if state.ext != nil && !state.legacy && state.record.Declarations != len(state.ext.Installation.Members) {
		return false
	}
	return true
}

func (p *intarrayProvider) validLegacyMember(state *ownerImportState, declaration int) bool {
	return !state.legacy || declaration < intarrayGiSTProcedureStart
}

func (p *intarrayProvider) validateMemberOrigin(state *ownerImportState, origin *catalog.InstalledOrigin) bool {
	return !p.stockOwnerImport(state) || state.legacy || state.record.Declarations == len(origin.Installation.Members)
}

func (p *intarrayProvider) validateLegacyCohort(state *ownerImportState) bool {
	if !state.legacy || state.ext == nil {
		return true
	}
	// A genuine uncounted predecessor cannot name any new GiST or GIN role.
	// Only the exact complete live installer suffix may be implicit.
	if err := validateLegacyIntarrayGiST(state.view, state.ext); err != nil {
		return false
	}
	if err := validateLegacyIntarrayGIN(state.view, state.ext); err != nil {
		return false
	}
	for _, a := range state.ext.Installation.Members[intarrayGiSTProcedureStart:] {
		if state.seen[a] {
			return false
		}
		state.seen[a] = true
	}
	return true
}

func (*intarrayProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if in.slot == 0 && in.t.SQLType.IsQueryInt() || in.slot == 3 && in.t.SQLType.IsIntbigGkey() {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

func (*intarrayProvider) validateInstalledClass(v catalog.Read, class *catalog.OperatorClass) error {
	if class.Method == intarrayGINMethod || class.Origin.Declaration == IntarrayGINClassSlot {
		// Current installation admission checks the declaration, not
		// optional surviving family rows. A retired callback invalidates
		// new class binding without revoking unrelated declarations.
		if _, ok := intarrayGINClassInstallation(v, class); !ok {
			return fmt.Errorf("stuntgres: invalid installed intarray GIN class declaration")
		}
	} else {
		family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
		if err := ValidateIntarrayGiSTClassBindings(v, class, family); err != nil {
			return err
		}
	}
	return nil
}

// Control implements catalog.ExtensionImplementation.
func (p *intarrayProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *intarrayProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.5"}}
}

var StockIntarray = &intarrayProvider{control: catalog.ExtensionControl{Version: "1.5", Trusted: true, Superuser: true, Relocatable: true, Comment: new("functions, operators, and index support for 1-D arrays of integers")}}

const IntarrayTypeContext = "SQL statement \"CREATE TYPE query_int (\n\tINTERNALLENGTH = -1,\n\tINPUT = bqarr_in,\n\tOUTPUT = bqarr_out\n)\"\nextension script file \"intarray--1.2.sql\", near line 21"
const intarrayInputContext = "SQL statement \"CREATE FUNCTION bqarr_in(cstring)\nRETURNS query_int\nAS '$libdir/_int'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 11"

func QueryIntSignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

const intarrayCStringSignature = catalog.ProcedureSignature("2275")

func (p *intarrayProvider) remapProcedure(n, d *catalog.Procedure, address func(ids.ObjectAddress) ids.ObjectAddress) {
	if p == nil {
		return
	}
	// Intarray's big GiST union returns its installed key type from
	// internal-only formals; its same callback uses the type in formals.
	n.Result = address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: n.Result}).ObjectID
	if d.Signature != intarrayCStringSignature {
		n.Signature = remapSignatureTypeOIDs(n.Signature, address, true)
	}
}

func (p *intarrayProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid intarray manifest") }
	if !currentManifest(v, ext) {
		return invalid()
	}
	if p != StockIntarray || ext.Name() != "intarray" || ext.Version != p.control.Version || !ValidIntarrayMemberCount(len(ext.Members)) {
		return invalid()
	}
	for group := range 2 {
		slot := group * 3
		if ext.Members[slot].ClassID != ids.TypeClassID ||
			ext.Members[slot+1].ClassID != ids.ProcedureClassID ||
			ext.Members[slot+2].ClassID != ids.ProcedureClassID {
			return invalid()
		}
		base, ok := v.Type(ext.Members[slot])
		if !ok ||
			base.SQLType == nil ||
			base.Address() != ext.Members[slot] ||
			group == 0 && !base.SQLType.IsQueryInt() ||
			group == 1 && !base.SQLType.IsIntbigGkey() ||
			base.Extension != ext.Address() ||
			base.ObjectRevision == 0 ||
			base.Array == 0 {
			return invalid()
		}
		array, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
		if !ok ||
			array.SQLType == nil ||
			!array.SQLType.IsArray() ||
			array.SQLType.Concrete() != (group == 1) ||
			array.SQLType.Element() != base.SQLType ||
			array.Namespace() != base.Namespace() ||
			array.Owner != base.Owner ||
			array.Extension != (ids.ObjectAddress{}) {
			return invalid()
		}
		if err := validateRegisteredType(v, array); err != nil {
			return err
		}
		for _, address := range ext.Members[slot+1 : slot+3] {
			proc, ok := v.Procedure(address)
			if !ok {
				return invalid()
			}
			if _, err := ProcedureSymbol(v, proc); err != nil {
				return err
			}
		}
	}
	for slot := IntarraySetProcedureStart; slot < intarraySetOperatorStart; slot++ {
		if ext.Members[slot].ClassID != ids.ProcedureClassID {
			return invalid()
		}
		proc, ok := v.Procedure(ext.Members[slot])
		if !ok {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	for i, recipe := range intarraySetRecipes {
		address := ext.Members[intarraySetOperatorStart+i]
		op, ok := v.Operator(address)
		if !ok ||
			address.ClassID != ids.OperatorClassID ||
			op.Function != ext.Members[IntarraySetProcedureStart+i].ObjectID ||
			op.Left != 1007 ||
			op.Right != recipe.right ||
			op.Result != recipe.result {
			return invalid()
		}
		if !catalog.SameInstallation(op, ext.Installation) {
			return invalid()
		}
		if err := ValidateProviderHeader(v, op, ids.OperatorClassID); err != nil {
			return err
		}
		if err := catalog.ValidateInstalledClassOrigin(v, op); err != nil {
			return err
		}
		canonical, ok := ext.Installation.Declarations[intarraySetOperatorStart+i].(*catalog.Operator)
		if !ok || canonical.Name() != recipe.operator {
			return invalid()
		}
		var commutator, restriction, join ids.OID
		if recipe.commutator >= 0 {
			commutator = ext.Members[intarraySetOperatorStart+recipe.commutator].ObjectID
		}
		if i < 3 {
			restriction = ext.Members[IntarrayEstimatorStart+i].ObjectID
			join = ext.Members[IntarrayEstimatorStart+3+i].ObjectID
		}
		if op.Commutator != commutator || op.Restriction != restriction || op.Join != join || op.Negator != 0 || op.Hash || op.Merge {
			return invalid()
		}
	}
	if err := p.validateSlice(v, ext); err != nil {
		return err
	}
	if err := p.validateSort(v, ext); err != nil {
		return err
	}
	if err := p.validateQuery(v, ext); err != nil {
		return err
	}
	if err := validateIntarrayGiSTRecipe(v, ext, false); err != nil {
		return err
	}
	class, ok := v.OperatorClass(ext.Members[IntarrayGINClassSlot].ObjectID)
	if !ok || !intarrayInstalledRole(class, ext.Installation, IntarrayGINClassSlot) {
		return invalid()
	}
	_, err := IntarrayGINClassBindings(v, class)
	return err
}

func (p *intarrayProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func (*intarrayProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockIntarray.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	roles := make([]installedTypeRole, 2)
	for i, name := range intarrayTypeNames {
		typ, ok := v.Type(ext.Installation.Members[i*3])
		if !ok || !catalog.SameInstallation(typ, ext.Installation) {
			return nil, fmt.Errorf("stuntgres: missing installed intarray type role")
		}
		roles[i] = installedTypeRole{name, typ}
	}
	return roles, nil
}
func (*intarrayProvider) OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error) {
	return "", false, nil
}

func (*intarrayProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = len(in.ext.Members)
	if !ValidIntarrayMemberCount(id.count) ||
		in.slot < 0 ||
		in.slot >= IntarrayGINClassSlot ||
		in.slot >= intarrayGiSTRangeFamily && in.slot < IntarrayGINQueryExtractSlot ||
		in.slot >= IntarrayQueryOperatorStart && in.slot < intarrayQueryOperatorEnd ||
		in.slot >= IntarraySliceOperatorStart && in.slot < IntarraySortProcedureStart ||
		in.slot >= intarraySetOperatorStart && in.slot < IntarraySliceProcedureStart ||
		in.slot == 0 ||
		in.slot == 3 ||
		in.ext.Provider != "intarray" ||
		in.ext.Version != "1.5" {
		return id, false
	}
	installed := catalog.InstalledRoutineDeclaration{}
	if in.slot >= IntarrayGINQueryExtractSlot {
		spec := intarrayGINRoutines[in.slot-IntarrayGINQueryExtractSlot]
		if in.ext.Declarations[in.slot].Name() != spec.name {
			return id, false
		}
		id.name, id.signature, id.result = spec.name, spec.signature, spec.result
		installed.Parallel = 's'
	} else if in.slot >= intarrayGiSTProcedureStart {
		var ok bool
		id, ok = intarrayGiSTProcedureIdentity(in, id)
		if !ok {
			return id, false
		}
		installed = intarrayGiSTSupportDeclaration
	} else if in.slot >= IntarrayQueryProcedureStart {
		var ok bool
		id, ok = intarrayQueryProcedureIdentity(in, id)
		if !ok {
			return id, false
		}
		installed.Parallel = 's'
	} else if in.slot >= IntarraySetProcedureStart {
		id.name, id.signature, id.result, id.volatility = intarrayProcedureDeclaration(in.slot)
	} else {
		baseSlot := in.slot / 3 * 3
		base, ok := in.v.Type(in.ext.Members[baseSlot])
		if !ok ||
			base.SQLType == nil ||
			!catalog.SameInstallation(base, in.ext) ||
			baseSlot == 0 && !base.SQLType.IsQueryInt() ||
			baseSlot == 3 && !base.SQLType.IsIntbigGkey() {
			return id, false
		}
		if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
			return id, false
		}
		id.name = intarrayIONames[in.slot/3*2+in.slot%3-1]
		id.signature, id.result = "2275", ids.OID(base.SQLType.ID())
		if in.slot%3 == 2 {
			id.signature, id.result = QueryIntSignature(base.SQLType.ID()), 2275
		}
	}
	if in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/_int", HasBinary: true}) ||
		in.p.Installed != installed ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil ||
		len(in.p.Body) != 0 {
		return id, false
	}
	return id, true
}
