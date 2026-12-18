package extension

import (
	"fmt"
	"strconv"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type ltreeProvider struct {
	defaultOwnerImportPolicy
	control catalog.ExtensionControl
}

func (*ltreeProvider) countedRelease(name, version string) (catalog.ExtensionImplementation, int, bool) {
	if name == "ltree" && version == StockLtree.control.Version {
		return StockLtree, LtreeMemberCount, true
	}
	return nil, 0, false
}

func (*ltreeProvider) stockOwnerImport(state *ownerImportState) bool {
	return state.implementation == StockLtree && state.record.Name == "ltree" && state.record.Version == StockLtree.control.Version
}

func (p *ltreeProvider) prepareRecord(state *ownerImportState) bool {
	if !p.stockOwnerImport(state) {
		return true
	}
	state.legacy = state.record.Declarations == 0
	if state.ext != nil {
		if err := validateInstallationHeader(state.view, state.ext, StockLtree); err != nil {
			return false
		}
		state.installation = state.ext.Installation
	}
	return true
}

func (p *ltreeProvider) validReplayOrdinaryMember(state *ownerImportState, d catalog.Descriptor) bool {
	return !state.legacy || catalog.DescriptorOrigin(d) == nil
}

func (p *ltreeProvider) validLegacyMember(state *ownerImportState, declaration int) bool {
	return !state.legacy || declaration < LtreeGiSTStorageTypeSlot
}

func (p *ltreeProvider) validateMemberOrigin(state *ownerImportState, origin *catalog.InstalledOrigin) bool {
	if !p.stockOwnerImport(state) {
		return true
	}
	if state.installation == nil {
		state.installation = origin.Installation
	}
	return origin.Installation == state.installation
}

func (p *ltreeProvider) validateInstalledMember(state *ownerImportState, d catalog.Descriptor, origin *catalog.InstalledOrigin) bool {
	if !p.stockOwnerImport(state) ||
		(origin.Declaration != LtreeGiSTClassSlot && origin.Declaration != LtreeArrayGiSTClassSlot) {
		return true
	}
	class, ok := d.(*catalog.OperatorClass)
	if !ok {
		return false
	}
	family, _ := state.view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	return ValidateLtreeGiSTClassBindings(state.view, class, family) == nil
}

func (p *ltreeProvider) validateLegacyCohort(state *ownerImportState) bool {
	if !p.stockOwnerImport(state) {
		return true
	}
	installation := state.installation
	if !installation.Valid() || installation.Version != state.record.Version ||
		len(installation.Members) != LtreeMemberCount {
		return false
	}
	if state.ext == nil {
		if _, present := state.view.Extension(installation.Cohort); present {
			return false
		}
	}
	if state.legacy && state.ext != nil {
		// The current installer supplies the entire appended suffix;
		// the record must describe all surviving predecessor members.
		if err := validateLegacyLtreeGiST(state.view, state.ext); err != nil {
			return false
		}
		for _, a := range installation.Members[LtreeGiSTStorageTypeSlot:] {
			if state.seen[a] {
				return false
			}
			state.seen[a] = true
		}
	} else if state.legacy {
		// A retired uncounted predecessor has no installer to supply an
		// implicit suffix and must not retain any appended GiST member.
		for _, a := range installation.Members[LtreeGiSTStorageTypeSlot:] {
			if state.view.Get(a) != nil {
				return false
			}
		}
	}
	for slot, a := range installation.Members {
		if d := state.view.Get(a); d != nil {
			origin := catalog.DescriptorOrigin(d)
			if !state.seen[a] || !origin.Valid(a) || origin.Installation != installation || origin.Declaration != slot {
				return false
			}
		}
	}
	return true
}

func (*ltreeProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if in.slot == LtreeGiSTStorageTypeSlot || in.slot == LtreeGiSTStorageArraySlot {
		if err := validateLtreeGiSTStorageOrigin(in.v, in.i, invalidTypeOrigin); err != nil {
			return typeOriginRejected, err
		}
		return typeOriginComplete, nil
	}
	for _, r := range ltreeRecipes {
		if in.slot == r.slot && r.accept(in.t.SQLType) {
			return typeOriginAccepted, nil
		}
	}
	return typeOriginRejected, nil
}

func (*ltreeProvider) validateInstalledClass(v catalog.Read, class *catalog.OperatorClass) error {
	if class.Origin.Declaration == LtreeGiSTClassSlot || class.Origin.Declaration == LtreeArrayGiSTClassSlot {
		family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
		if err := ValidateLtreeGiSTClassBindings(v, class, family); err != nil {
			return err
		}
	} else if err := ValidateLtreeClassBindings(v, class); err != nil {
		return err
	}
	return nil
}

func (p *ltreeProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

func (p *ltreeProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *ltreeProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.3"}}
}

var StockLtree = &ltreeProvider{control: catalog.ExtensionControl{Version: "1.3", Trusted: true, Superuser: true, Relocatable: true, Comment: new("data type for hierarchical tree-like structures")}}

// Each scalar owns a fixed type/input/output triple. Keep the existing slots stable.
var ltreeRecipes = [...]struct {
	slot          int
	name          string
	input, output string
	constructor   func(sqltype.ID, string, string) (*sqltype.Descriptor, error)
	accept        func(*sqltype.Descriptor) bool
}{
	{0, "lquery", "lquery_in", "lquery_out", sqltype.Lquery, (*sqltype.Descriptor).IsLquery},
	{3, "ltree", "ltree_in", "ltree_out", sqltype.Ltree, (*sqltype.Descriptor).IsLtree},
	{6, "ltxtquery", "ltxtq_in", "ltxtq_out", sqltype.Ltxtquery, (*sqltype.Descriptor).IsLtxtquery},
}

const LtreeTypeContext = "SQL statement \"CREATE TYPE lquery (\n\tINTERNALLENGTH = -1,\n\tINPUT = lquery_in,\n\tOUTPUT = lquery_out,\n\tSTORAGE = extended\n)\"\nextension script file \"ltree--1.1.sql\", near line 315"
const ltreeInputContext = "SQL statement \"CREATE FUNCTION lquery_in(cstring)\nRETURNS lquery\nAS '$libdir/ltree'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"ltree--1.1.sql\", near line 305"

func LquerySignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

func (p *ltreeProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid ltree manifest") }
	if !currentManifest(v, ext) || p != StockLtree || ext.Name() != "ltree" || ext.Version != p.control.Version || len(ext.Members) != LtreeMemberCount {
		return invalid()
	}
	for _, recipe := range ltreeRecipes {
		slot := recipe.slot
		if ext.Members[slot].ClassID != ids.TypeClassID ||
			ext.Members[slot+1].ClassID != ids.ProcedureClassID ||
			ext.Members[slot+2].ClassID != ids.ProcedureClassID {
			return invalid()
		}
		base, ok := v.Type(ext.Members[slot])
		if !ok ||
			!recipe.accept(base.SQLType) ||
			base.Address() != ext.Members[slot] ||
			base.Extension != ext.Address() ||
			base.ObjectRevision == 0 ||
			base.Array == 0 {
			return invalid()
		}
		if err := ValidateProviderHeader(v, base, ids.TypeClassID); err != nil {
			return err
		}
		array, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
		if !ok ||
			array.SQLType == nil ||
			!array.SQLType.IsArray() ||
			array.SQLType.Concrete() != (slot != 6) ||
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
	for index := range ltreeArrayRecipes {
		if ext.Members[LtreeArrayProcedureStart+index].ClassID != ids.ProcedureClassID || ext.Members[LtreeArrayOperatorStart+index].ClassID != ids.OperatorClassID {
			return invalid()
		}
		proc, ok := v.Procedure(ext.Members[LtreeArrayProcedureStart+index])
		if !ok {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
		if err := validateLtreeArrayOperator(v, ext.Installation, index); err != nil {
			return err
		}
	}
	base, ok := v.Type(ext.Members[3])
	if !ok {
		return invalid()
	}
	if err := validateLtreeComparisons(v, ext, base); err != nil {
		return err
	}
	if err := validateLtreeHierarchy(v, ext, base); err != nil {
		return err
	}
	if err := validateLtreePaths(v, ext); err != nil {
		return err
	}
	if err := validateLtreeLquery(v, ext); err != nil {
		return err
	}
	if err := validateLtreeLtxtquery(v, ext, base); err != nil {
		return err
	}
	return validateLtreeGiSTRecipe(v, ext, false)
}

func (p *ltreeProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func (*ltreeProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockLtree.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	roles := make([]installedTypeRole, len(ltreeRecipes)+1)
	for i, recipe := range ltreeRecipes {
		t, ok := v.Type(ext.Installation.Members[recipe.slot])
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing installed type role")
		}
		roles[i] = installedTypeRole{recipe.name, t}
	}
	storage, ok := v.Type(ext.Installation.Members[LtreeGiSTStorageTypeSlot])
	if !ok || !storage.SQLType.IsLtreeGiST() || !catalog.SameInstallation(storage, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed ltree GiST storage role")
	}
	roles[len(ltreeRecipes)] = installedTypeRole{ltreeGiSTTypeName, storage}
	return roles, nil
}
func (*ltreeProvider) OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error) {
	return "", false, nil
}

func (*ltreeProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = LtreeMemberCount
	if len(in.ext.Members) != id.count || in.slot < 0 || in.slot >= id.count || ltreeMemberClass(in.slot) != ids.ProcedureClassID {
		return id, false
	}
	if in.slot >= LtreeGiSTStorageInputSlot {
		return ltreeGiSTProcedureIdentity(in)
	}
	if in.slot >= LtreePathProcedureStart && in.slot < LtreePathOperatorStart {
		var err error
		id.signature, id.result, err = ltreePathSignature(in.v, in.ext, in.slot-LtreePathProcedureStart)
		if err != nil {
			return id, false
		}
		id.name = ltreePathRecipes[in.slot-LtreePathProcedureStart].symbol
		id.sqlName = ltreePathRecipes[in.slot-LtreePathProcedureStart].name
	} else if in.slot >= LtreeLqueryProcedureStart && in.slot < LtreeLqueryOperatorStart {
		index := in.slot - LtreeLqueryProcedureStart
		left, right, err := ltreeLqueryTypes(in.v, in.ext, index)
		if err != nil {
			return id, false
		}
		id.name = LtreeLqueryProcedureSymbol(sqltype.LtreeLqueryOperation(index))
		id.signature = catalog.ProcedureSignature(fmt.Sprintf("%d,%d", left.ID(), right.ID()))
		id.result = 16
	} else if in.slot >= LtreeLtxtqueryProcedureStart && in.slot < LtreeLtxtqueryOperatorStart {
		index := in.slot - LtreeLtxtqueryProcedureStart
		left, right, err := ltreeLtxtqueryTypes(in.v, in.ext, index)
		if err != nil {
			return id, false
		}
		id.name = LtreeLtxtqueryProcedureSymbol(sqltype.LtreeLtxtqueryOperation(index))
		id.signature, id.result = catalog.ProcedureSignature(fmt.Sprintf("%d,%d", left.ID(), right.ID())), 16
	} else if in.slot >= LtreeHierarchyProcedureStart && in.slot < LtreeHierarchyOperatorStart {
		base, ok := in.v.Type(in.ext.Members[3])
		if !ok || base.SQLType == nil || !base.SQLType.IsLtree() || !catalog.SameInstallation(base, in.ext) {
			return id, false
		}
		if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
			return id, false
		}
		id.name = LtreeHierarchyProcedureSymbol(sqltype.LtreeHierarchyOperation(in.slot - LtreeHierarchyProcedureStart))
		id.signature = catalog.ProcedureSignature(fmt.Sprintf("%d,%d", base.SQLType.ID(), base.SQLType.ID()))
		id.result = 16
	} else if in.slot >= LtreeComparisonProcedureStart && in.slot < LtreeComparisonOperatorStart {
		base, ok := in.v.Type(in.ext.Members[3])
		if !ok || base.SQLType == nil || !base.SQLType.IsLtree() || !catalog.SameInstallation(base, in.ext) {
			return id, false
		}
		if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
			return id, false
		}
		id.name, id.signature, id.result = LtreeComparisonDeclaration(in.slot-LtreeComparisonProcedureStart, base.SQLType.ID())
	} else if in.slot >= LtreeArrayProcedureStart {
		index := in.slot - LtreeArrayProcedureStart
		var err error
		id.signature, id.result, err = ltreeArraySignature(in.v, in.ext, index)
		if err != nil {
			return id, false
		}
		id.name = ltreeArrayRecipes[index].name
	} else {
		recipe := ltreeRecipes[in.slot/3]
		base, ok := in.v.Type(in.ext.Members[recipe.slot])
		if !ok || !recipe.accept(base.SQLType) || !catalog.SameInstallation(base, in.ext) || base.Namespace() == (ids.ObjectAddress{}) || base.Revision() == 0 {
			return id, false
		}
		if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
			return id, false
		}
		id.name, id.signature, id.result = recipe.input, "2275", ids.OID(base.SQLType.ID())
		if in.slot%3 == 2 {
			id.name, id.signature, id.result = recipe.output, LquerySignature(base.SQLType.ID()), 2275
		}
	}
	if in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/ltree", HasBinary: true}) ||
		in.p.Installed != (catalog.InstalledRoutineDeclaration{}) ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil ||
		len(in.p.Body) != 0 {
		return id, false
	}
	return id, true
}
