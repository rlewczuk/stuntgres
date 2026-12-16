package extension

import (
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type hstoreProvider struct{ control catalog.ExtensionControl }

func (*hstoreProvider) ownsFixedOutputs(*catalog.Procedure) bool { return true }

func (*hstoreProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if in.slot == HstoreTypeSlot && in.t.SQLType.IsHstore() || in.slot == HstoreGistKeyTypeSlot && in.t.SQLType.IsGhstore() {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

const (
	HstoreTypeSlot = iota
	hstoreInputSlot
	hstoreOutputSlot
	HstoreArrayProcedureSlot
	HstoreMatrixProcedureSlot
	HstoreJSONProcedureSlot
	HstoreJSONLooseProcedureSlot
	HstoreArrayOperatorSlot
	HstoreMatrixOperatorSlot
	HstoreJSONBProcedureSlot
	HstoreJSONBLooseProcedureSlot
	HstoreJSONBCastSlot
	HstoreComparisonProcedureStart
	HstoreComparisonOperatorStart = HstoreComparisonProcedureStart + 9
	HstoreBtreeFamilySlot         = HstoreComparisonOperatorStart + 6
	HstoreBtreeClassSlot          = HstoreBtreeFamilySlot + 1
	HstoreHashFamilySlot          = HstoreBtreeClassSlot + 1
	HstoreHashClassSlot           = HstoreHashFamilySlot + 1
)

const (
	HstoreTextConstructorSlot = HstoreHashClassSlot + 1 + iota
	HstoreArraysConstructorSlot
	HstoreArrayConstructorSlot
	HstoreFetchSlot
	HstoreSliceSlot
	HstoreExistsSlot
	HstoreDefinedSlot
	HstoreFetchOperatorSlot
	HstoreSliceOperatorSlot
	HstoreExistsAllSlot
	HstoreExistsAnySlot
	HstoreContainsSlot
	HstoreContainedSlot
	HstoreKeysSlot
	HstoreValuesSlot
	hstoreExistsOperatorSlot
	hstoreExistsAllOperatorSlot
	hstoreExistsAnyOperatorSlot
	hstoreContainsOperatorSlot
	hstoreContainedOperatorSlot
	HstoreRecordConstructorSlot
	HstorePopulateRecordSlot
	HstorePopulateRecordOperatorSlot
	HstoreSkeysSlot
	HstoreSvalsSlot
	HstoreEachSlot
	HstoreConcatSlot
	HstoreDeleteSlot
	HstoreDeleteArraySlot
	HstoreDeleteHstoreSlot
	HstoreUpdateSliceSlot
	HstoreConcatOperatorSlot
	hstoreDeleteOperatorSlot
	hstoreDeleteArrayOperatorSlot
	HstoreDeleteHstoreOperatorSlot
	// Preserve the installed hstore subscript handler's declaration ordinal.
	hstoreSubscriptHandlerSlot
)

const (
	HstoreGistKeyTypeSlot = hstoreSubscriptHandlerSlot + 1 + iota
	HstoreGistKeyInputSlot
	HstoreGistKeyOutputSlot
	hstoreGistConsistentSlot
	hstoreGistUnionSlot
	hstoreGistCompressSlot
	hstoreGistDecompressSlot
	hstoreGistPenaltySlot
	hstoreGistPicksplitSlot
	hstoreGistSameSlot
	HstoreGistOptionsSlot
	hstoreGinExtractSlot
	hstoreGinQuerySlot
	hstoreGinConsistentSlot
	HstoreGistFamilySlot
	HstoreGistClassSlot
	HstoreGinFamilySlot
	HstoreGinClassSlot
	HstoreMemberCount
)

func (p *hstoreProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

var StockHstore = &hstoreProvider{control: catalog.ExtensionControl{Version: "1.8", Trusted: true, Superuser: true, Relocatable: true, Comment: new("data type for storing sets of (key, value) pairs")}}

func (p *hstoreProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *hstoreProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.8"}}
}

func HstoreSignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

type hstoreRoutine struct {
	slot                    int
	name, symbol, signature string
	result                  sqltype.ID
	strict                  bool
}

var hstoreRoutines = [...]hstoreRoutine{
	{hstoreInputSlot, "hstore_in", "hstore_in", "2275", 0, true},
	{hstoreOutputSlot, "hstore_out", "hstore_out", "hstore", 2275, true},
	{HstoreArrayProcedureSlot, "hstore_to_array", "hstore_to_array", "hstore", 1009, true},
	{HstoreMatrixProcedureSlot, "hstore_to_matrix", "hstore_to_matrix", "hstore", 1009, true},
	{HstoreJSONProcedureSlot, "hstore_to_json", "hstore_to_json", "hstore", 114, true},
	{HstoreJSONLooseProcedureSlot, "hstore_to_json_loose", "hstore_to_json_loose", "hstore", 114, true},
	{HstoreJSONBProcedureSlot, "hstore_to_jsonb", "hstore_to_jsonb", "hstore", 3802, true},
	{HstoreJSONBLooseProcedureSlot, "hstore_to_jsonb_loose", "hstore_to_jsonb_loose", "hstore", 3802, true},
	{HstoreTextConstructorSlot, "hstore", "hstore_from_text", "25,25", 0, false},
	{HstoreArraysConstructorSlot, "hstore", "hstore_from_arrays", "1009,1009", 0, false},
	{HstoreArrayConstructorSlot, "hstore", "hstore_from_array", "1009", 0, true},
	{HstoreFetchSlot, "fetchval", "hstore_fetchval", "hstore,25", 25, true},
	{HstoreSliceSlot, "slice_array", "hstore_slice_to_array", "hstore,1009", 1009, true},
	{HstoreExistsSlot, "exist", "hstore_exists", "hstore,25", 16, true},
	{HstoreDefinedSlot, "defined", "hstore_defined", "hstore,25", 16, true},
	{HstoreExistsAllSlot, "exists_all", "hstore_exists_all", "hstore,1009", 16, true},
	{HstoreExistsAnySlot, "exists_any", "hstore_exists_any", "hstore,1009", 16, true},
	{HstoreContainsSlot, "hs_contains", "hstore_contains", "hstore,hstore", 16, true},
	{HstoreContainedSlot, "hs_contained", "hstore_contained", "hstore,hstore", 16, true},
	{HstoreKeysSlot, "akeys", "hstore_akeys", "hstore", 1009, true},
	{HstoreValuesSlot, "avals", "hstore_avals", "hstore", 1009, true},
	{HstoreRecordConstructorSlot, "hstore", "hstore_from_record", "2249", 0, false},
	{HstorePopulateRecordSlot, "populate_record", "hstore_populate_record", "2283,hstore", 2283, false},
	{HstoreSkeysSlot, "skeys", "hstore_skeys", "hstore", 25, true},
	{HstoreSvalsSlot, "svals", "hstore_svals", "hstore", 25, true},
	{HstoreEachSlot, "each", "hstore_each", "hstore", 2249, true},
	{HstoreConcatSlot, "hs_concat", "hstore_concat", "hstore,hstore", 0, true},
	{HstoreDeleteSlot, "delete", "hstore_delete", "hstore,25", 0, true},
	{HstoreDeleteArraySlot, "delete", "hstore_delete_array", "hstore,1009", 0, true},
	{HstoreDeleteHstoreSlot, "delete", "hstore_delete_hstore", "hstore,hstore", 0, true},
	{HstoreUpdateSliceSlot, "slice", "hstore_slice_to_hstore", "hstore,1009", 0, true},
	{hstoreSubscriptHandlerSlot, "hstore_subscript_handler", "hstore_subscript_handler", "2281", 2281, true},
}

var hstoreEachOutputs = catalog.NewRoutineOutputs([]ids.OID{25, 25}, "hs", "key", "value")

func hstoreRoutineDeclaration(slot int) catalog.InstalledRoutineDeclaration {
	if slot >= HstoreGistKeyInputSlot && slot <= hstoreGinConsistentSlot {
		return catalog.InstalledRoutineDeclaration{Parallel: 's'}
	}
	switch slot {
	case HstoreSkeysSlot, HstoreSvalsSlot:
		return catalog.InstalledRoutineDeclaration{ReturnsSet: true, Rows: 1000, Parallel: 's'}
	case HstoreEachSlot:
		return catalog.InstalledRoutineDeclaration{ReturnsSet: true, Rows: 1000, Parallel: 's', ArgumentNames: [4]string{"hs"}, Outputs: hstoreEachOutputs}
	default:
		return catalog.InstalledRoutineDeclaration{}
	}
}

func hstoreRoutineAt(slot int) (hstoreRoutine, bool) {
	if slot >= HstoreComparisonProcedureStart && slot < HstoreComparisonOperatorStart {
		kind := slot - HstoreComparisonProcedureStart
		name, _, result := HstoreComparisonDeclaration(kind, 0)
		signature := "hstore,hstore"
		if kind == 7 {
			signature = "hstore"
		} else if kind == 8 {
			signature = "hstore,20"
		}
		return hstoreRoutine{slot, name, name, signature, sqltype.ID(result), true}, true
	}
	if slot >= HstoreGistKeyInputSlot && slot <= hstoreGinConsistentSlot {
		return hstoreIndexRoutines[slot-HstoreGistKeyInputSlot], true
	}
	for _, r := range hstoreRoutines {
		if r.slot == slot {
			return r, true
		}
	}
	return hstoreRoutine{}, false
}
func (r hstoreRoutine) keyResult() bool {
	return r.slot == HstoreGistKeyInputSlot || r.slot == hstoreGistUnionSlot
}

func (r hstoreRoutine) declaration(base, key sqltype.ID) (catalog.ProcedureSignature, ids.OID) {
	signature := r.signature
	if base != 0 {
		signature = strings.ReplaceAll(signature, "hstore", string(HstoreSignature(base)))
	}
	if key != 0 {
		signature = strings.ReplaceAll(signature, "$key", string(HstoreSignature(key)))
	}
	result := r.result
	if r.keyResult() {
		result = key
	} else if result == 0 {
		result = base
	}
	return catalog.ProcedureSignature(signature), ids.OID(result)
}

type hstoreOperator struct {
	slot, procedure   int
	name              string
	right, result     sqltype.ID
	rightHstore       bool
	commutator        int
	restriction, join ids.OID
}

var hstoreOperators = [...]hstoreOperator{
	{slot: HstoreArrayOperatorSlot, procedure: HstoreArrayProcedureSlot, name: "%%", result: 1009},
	{slot: HstoreMatrixOperatorSlot, procedure: HstoreMatrixProcedureSlot, name: "%#", result: 1009},
	{slot: HstoreFetchOperatorSlot, procedure: HstoreFetchSlot, name: "->", right: 25, result: 25},
	{slot: HstoreSliceOperatorSlot, procedure: HstoreSliceSlot, name: "->", right: 1009, result: 1009},
	{slot: hstoreExistsOperatorSlot, procedure: HstoreExistsSlot, name: "?", right: 25, result: 16, restriction: 5040, join: 5041},
	{slot: hstoreExistsAllOperatorSlot, procedure: HstoreExistsAllSlot, name: "?&", right: 1009, result: 16, restriction: 5040, join: 5041},
	{slot: hstoreExistsAnyOperatorSlot, procedure: HstoreExistsAnySlot, name: "?|", right: 1009, result: 16, restriction: 5040, join: 5041},
	{slot: hstoreContainsOperatorSlot, procedure: HstoreContainsSlot, name: "@>", rightHstore: true, result: 16, commutator: hstoreContainedOperatorSlot, restriction: 5040, join: 5041},
	{slot: hstoreContainedOperatorSlot, procedure: HstoreContainedSlot, name: "<@", rightHstore: true, result: 16, commutator: hstoreContainsOperatorSlot, restriction: 5040, join: 5041},
	{slot: HstorePopulateRecordOperatorSlot, procedure: HstorePopulateRecordSlot, name: "#=", rightHstore: true, result: 2283},
	{slot: HstoreConcatOperatorSlot, procedure: HstoreConcatSlot, name: "||", rightHstore: true},
	{slot: hstoreDeleteOperatorSlot, procedure: HstoreDeleteSlot, name: "-", right: 25},
	{slot: hstoreDeleteArrayOperatorSlot, procedure: HstoreDeleteArraySlot, name: "-", right: 1009},
	{slot: HstoreDeleteHstoreOperatorSlot, procedure: HstoreDeleteHstoreSlot, name: "-", rightHstore: true},
}

func HstoreOperatorSlot(slot int) bool {
	if slot >= HstoreComparisonOperatorStart && slot < HstoreBtreeFamilySlot {
		return true
	}
	for _, r := range hstoreOperators {
		if r.slot == slot {
			return true
		}
	}
	return false
}
func (r hstoreOperator) operands(base sqltype.ID) (ids.OID, ids.OID) {
	if r.slot == HstorePopulateRecordOperatorSlot {
		return 2283, ids.OID(base)
	}
	if r.slot == HstoreArrayOperatorSlot || r.slot == HstoreMatrixOperatorSlot {
		return 0, ids.OID(base)
	}
	if r.rightHstore {
		return ids.OID(base), ids.OID(base)
	}
	return ids.OID(base), ids.OID(r.right)
}

func (r hstoreOperator) resultOID(base sqltype.ID) ids.OID {
	if r.result == 0 {
		return ids.OID(base)
	}
	return ids.OID(r.result)
}

func (r hstoreOperator) commutatorOID(ext *catalog.Extension) ids.OID {
	if r.commutator == 0 {
		return 0
	}
	return ext.Members[r.commutator].ObjectID
}

func (p *hstoreProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid hstore manifest") }
	if !currentManifest(v, ext) || p != StockHstore || ext.Name() != "hstore" || ext.Version != p.control.Version || len(ext.Members) != HstoreMemberCount {
		return invalid()
	}
	seen := make(map[ids.ObjectAddress]bool, HstoreMemberCount)
	for i, address := range ext.Members {
		class := hstoreMemberClass(i)
		if address.ClassID != class || address.ObjectID == 0 || address.SubID != 0 || seen[address] {
			return invalid()
		}
		seen[address] = true
	}
	base, err := validateHstoreTypeRecipe(v, ext, HstoreTypeSlot, "hstore")
	if err != nil {
		return err
	}
	if _, err := validateHstoreTypeRecipe(v, ext, HstoreGistKeyTypeSlot, "ghstore"); err != nil {
		return err
	}
	for _, recipes := range [2][]hstoreRoutine{hstoreRoutines[:], hstoreIndexRoutines[:]} {
		for _, recipe := range recipes {
			proc, ok := v.Procedure(ext.Members[recipe.slot])
			if !ok {
				return invalid()
			}
			if _, err := ProcedureSymbol(v, proc); err != nil {
				return err
			}
		}
	}
	for _, recipe := range hstoreOperators {
		if err := validateHstoreOperator(v, ext, base, recipe.slot); err != nil {
			return err
		}
	}
	cast, ok := v.Cast(base.SQLType.ID(), sqltype.JSONB)
	if !ok ||
		cast.Address() != ext.Members[HstoreJSONBCastSlot] ||
		cast.Extension != ext.Address() ||
		cast.Function != ext.Members[HstoreJSONBProcedureSlot] ||
		cast.Context != "e" ||
		cast.Method != "f" ||
		cast.InputCast != (ids.ObjectAddress{}) ||
		cast.ResultCast != (ids.ObjectAddress{}) ||
		cast.GeneratedRange != (ids.ObjectAddress{}) {
		return invalid()
	}
	if err := (catalog.CastProvider{}).Validate(v, cast); err != nil {
		return err
	}
	if err := validateHstoreComparisons(v, ext, base); err != nil {
		return err
	}
	for _, recipe := range hstoreSearchClasses {
		family, ok := v.OperatorFamily(ext.Members[recipe.familySlot])
		if !ok || family.Name() != recipe.name || family.Namespace() != ext.TargetNamespace || family.Extension != ext.Address() {
			return invalid()
		}
		class, ok := v.OperatorClass(ext.Members[recipe.classSlot].ObjectID)
		if !ok || class.Name() != recipe.name || class.Namespace() != ext.TargetNamespace || class.Extension != ext.Address() {
			return invalid()
		}
		if _, err := hstoreSearchClassBindings(v, class, true); err != nil {
			return err
		}
	}
	return nil
}

func validateHstoreTypeRecipe(v catalog.Read, ext *catalog.Extension, slot int, name string) (*catalog.Type, error) {
	invalid := func() (*catalog.Type, error) { return nil, fmt.Errorf("stuntgres: invalid hstore type manifest") }
	base, ok := v.Type(ext.Members[slot])
	if !ok || base.Name() != name || base.Namespace() != ext.TargetNamespace || base.Extension != ext.Address() || base.Array == 0 {
		return invalid()
	}
	if _, err := hstoreInstalledType(v, ext.Installation, slot); err != nil {
		return nil, err
	}
	array, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
	if !ok ||
		array.SQLType == nil ||
		!array.SQLType.IsArray() ||
		!array.SQLType.Concrete() ||
		array.SQLType.Element() != base.SQLType ||
		array.Namespace() != base.Namespace() ||
		array.Owner != base.Owner ||
		array.Extension != (ids.ObjectAddress{}) ||
		array.Origin != nil {
		return invalid()
	}
	if err := validateRegisteredType(v, array); err != nil {
		return nil, err
	}
	return base, nil
}

// TypeSubscriptDeclaration names the handler slot of the hstore type slot.
func (p *hstoreProvider) TypeSubscriptDeclaration(declaration int) (int, bool) {
	return hstoreSubscriptHandlerSlot, declaration == HstoreTypeSlot
}

func (p *hstoreProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func (*hstoreProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockHstore.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	roles := make([]installedTypeRole, 0, 2)
	for _, role := range [...]struct {
		slot int
		name string
	}{{HstoreTypeSlot, "hstore"}, {HstoreGistKeyTypeSlot, "ghstore"}} {
		typ, err := hstoreInstalledType(v, ext.Installation, role.slot)
		if err != nil {
			return nil, err
		}
		roles = append(roles, installedTypeRole{role.name, typ})
	}
	return roles, nil
}
func (*hstoreProvider) OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error) {
	return "", false, nil
}

func validateHstoreOperator(v catalog.Read, ext *catalog.Extension, base *catalog.Type, slot int) error {
	for _, recipe := range hstoreOperators {
		if recipe.slot != slot {
			continue
		}
		left, right := recipe.operands(base.SQLType.ID())
		op, ok := v.Operator(ext.Members[slot])
		if !ok ||
			op.Address() != ext.Members[slot] ||
			op.Name() != recipe.name ||
			op.Extension != ext.Address() ||
			op.Left != left ||
			op.Right != right ||
			op.Result != recipe.resultOID(base.SQLType.ID()) ||
			op.Function != ext.Members[recipe.procedure].ObjectID ||
			op.Commutator != recipe.commutatorOID(ext) ||
			op.Negator != 0 ||
			op.Restriction != recipe.restriction ||
			op.Join != recipe.join ||
			op.Hash ||
			op.Merge {
			return fmt.Errorf("stuntgres: invalid hstore operator")
		}
		return ValidateProviderHeader(v, op, ids.OperatorClassID)
	}
	return fmt.Errorf("stuntgres: invalid hstore operator slot")
}
