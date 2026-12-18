package extension

import (
	"fmt"
	"slices"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type SegProvider struct {
	defaultOwnerImportPolicy
	control catalog.ExtensionControl
}

func (*SegProvider) stockOwnerImport(state *ownerImportState) bool {
	return state.implementation == StockSeg && state.record.Name == "seg" && state.record.Version == StockSeg.control.Version
}

func (p *SegProvider) validDeclarationCount(state *ownerImportState, count int) bool {
	return p.stockOwnerImport(state) && validSegMemberCount(count)
}

func (p *SegProvider) prepareRecord(state *ownerImportState) bool {
	if !p.stockOwnerImport(state) {
		return true
	}
	state.legacy = state.ext != nil && state.record.Declarations == 0
	if state.ext != nil {
		state.installation = state.ext.Installation
		if !state.installation.Valid() || state.installation.Cohort != state.ext.Address() {
			return false
		}
	}
	return true
}

func (p *SegProvider) validLegacyMember(state *ownerImportState, declaration int) bool {
	return !state.legacy || declaration < segGiSTProcedureStart
}

func (p *SegProvider) validateMemberOrigin(state *ownerImportState, origin *catalog.InstalledOrigin) bool {
	if !p.stockOwnerImport(state) {
		return true
	}
	if state.installation == nil {
		state.installation = origin.Installation
	} else if state.installation != origin.Installation {
		return false
	}
	return true
}

func (p *SegProvider) validateMemberTail(state *ownerImportState) bool {
	if !p.stockOwnerImport(state) {
		return true
	}
	installation := state.installation
	if _, ok := segGiSTClassDeclaration(installation); !ok ||
		state.record.Declarations != 0 && state.record.Declarations != len(installation.Members) ||
		state.record.Declarations == 0 && (state.ext == nil || len(installation.Members) != SegMemberCount) {
		return false
	}
	return true
}

func (p *SegProvider) validateLegacyCohort(state *ownerImportState) bool {
	if !state.legacy {
		return true
	}
	// Validate the omitted installer declarations in this candidate,
	// including at final import after all SQL has run.
	if err := validateLegacySegGiST(state.view, state.ext); err != nil {
		return false
	}
	for _, a := range state.ext.Installation.Members[segGiSTProcedureStart:] {
		if state.seen[a] {
			return false
		}
		state.seen[a] = true
	}
	return true
}

func (*SegProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if in.slot == 0 && in.t.SQLType.IsSeg() {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

func (*SegProvider) validateInstalledClass(v catalog.Read, class *catalog.OperatorClass) error {
	family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	if err := validateSegGiSTClassBindings(v, class, family, false); err != nil {
		return err
	}
	return nil
}

func (p *SegProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

// Control implements catalog.ExtensionImplementation.
func (p *SegProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *SegProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.4"}}
}

var StockSeg = &SegProvider{control: catalog.ExtensionControl{Version: "1.4", Trusted: true, Superuser: true, Relocatable: true, Comment: new("data type for representing line segments or floating-point intervals")}}

const segTypeContext = "SQL statement \"CREATE TYPE seg (\n\tINTERNALLENGTH = 12,\n\tINPUT = seg_in,\n\tOUTPUT = seg_out\n)\"\nextension script file \"seg--1.1.sql\", near line 18"
const segInputContext = "SQL statement \"CREATE FUNCTION seg_in(cstring)\nRETURNS seg\nAS '$libdir/seg'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"seg--1.1.sql\", near line 11"

func segSignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

func (p *SegProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid seg manifest") }
	if !currentManifest(v, ext) {
		return invalid()
	}
	if p != StockSeg || ext.Name() != "seg" || ext.Version != p.control.Version || !validSegMemberCount(len(ext.Members)) ||
		!slices.Equal(ext.Members, ext.Installation.Members) {
		return invalid()
	}
	if ext.Members[0].ClassID != ids.TypeClassID || ext.Members[1].ClassID != ids.ProcedureClassID || ext.Members[2].ClassID != ids.ProcedureClassID {
		return invalid()
	}
	base, ok := v.Type(ext.Members[0])
	if !ok ||
		base.SQLType == nil ||
		base.Address() != ext.Members[0] ||
		!base.SQLType.IsSeg() ||
		base.Extension != ext.Address() ||
		base.ObjectRevision == 0 ||
		base.Array == 0 {
		return invalid()
	}
	array, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
	if !ok ||
		array.SQLType == nil ||
		!array.SQLType.IsArray() ||
		array.SQLType.Concrete() ||
		array.SQLType.Element() != base.SQLType ||
		array.Namespace() != base.Namespace() ||
		array.Owner != base.Owner ||
		array.Extension != (ids.ObjectAddress{}) {
		return invalid()
	}
	if err := validateRegisteredType(v, array); err != nil {
		return err
	}
	for _, address := range ext.Members[1:segIntervalOperatorStart] {
		proc, ok := v.Procedure(address)
		if !ok {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	if err := p.validateInterval(v, ext, base); err != nil {
		return err
	}
	// The stage is still unpublished. Seal the dependency-owned family rows
	// only after checking each released signature and dependency.
	ext.Installation.FamilyMembers = make(map[ids.ObjectAddress]catalog.Descriptor, segGiSTFamilyMemberCount)
	return validateSegGiSTRecipe(v, ext, false)
}

func (p *SegProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}

func (p *SegProvider) ValidateDomainReplayType(view catalog.Read, t *catalog.Type) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid installed seg replay type") }
	if t == nil {
		return invalid()
	}
	installation, ok := catalog.OriginInstallation(t)
	if !ok || installation.Name() != "seg" || len(installation.Members) == 0 || installation.Members[0] != t.Address() {
		return invalid()
	}
	return nil
}
func (*SegProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockSeg.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	t, ok := v.Type(ext.Installation.Members[0])
	if !ok || !catalog.SameInstallation(t, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed type role")
	}
	return []installedTypeRole{{"seg", t}}, nil
}
func (*SegProvider) OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error) {
	return "", false, nil
}

func (*SegProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	return segCitextProcedureIdentity(in)
}
