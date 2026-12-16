package extension

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// REL_18_6 hstore declares these legacy GIN signatures, not the longer
// argument vectors accepted by the C callbacks. $key is the ghstore role.
var hstoreIndexRoutines = [...]hstoreRoutine{
	{HstoreGistKeyInputSlot, "ghstore_in", "ghstore_in", "2275", 0, true},
	{HstoreGistKeyOutputSlot, "ghstore_out", "ghstore_out", "$key", 2275, true},
	{hstoreGistConsistentSlot, "ghstore_consistent", "ghstore_consistent", "2281,hstore,21,26,2281", 16, true},
	{hstoreGistUnionSlot, "ghstore_union", "ghstore_union", "2281,2281", 0, true},
	{hstoreGistCompressSlot, "ghstore_compress", "ghstore_compress", "2281", 2281, true},
	{hstoreGistDecompressSlot, "ghstore_decompress", "ghstore_decompress", "2281", 2281, true},
	{hstoreGistPenaltySlot, "ghstore_penalty", "ghstore_penalty", "2281,2281,2281", 2281, true},
	{hstoreGistPicksplitSlot, "ghstore_picksplit", "ghstore_picksplit", "2281,2281", 2281, true},
	{hstoreGistSameSlot, "ghstore_same", "ghstore_same", "$key,$key,2281", 2281, true},
	{HstoreGistOptionsSlot, "ghstore_options", "ghstore_options", "2281", 2278, false},
	{hstoreGinExtractSlot, "gin_extract_hstore", "gin_extract_hstore", "hstore,2281", 2281, true},
	{hstoreGinQuerySlot, "gin_extract_hstore_query", "gin_extract_hstore_query", "hstore,2281,21,2281,2281", 2281, true},
	{hstoreGinConsistentSlot, "gin_consistent_hstore", "gin_consistent_hstore", "2281,21,hstore,23,2281,2281", 16, true},
}

func (*hstoreProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{count: HstoreMemberCount, kind: catalog.FunctionRoutine, volatility: expr.Immutable}
	if !hstoreRelease(in.v, in.ext) {
		return id, false
	}
	recipe, ok := hstoreRoutineAt(in.slot)
	if !ok {
		return id, false
	}
	id.name, id.sqlName, id.strict = recipe.symbol, recipe.name, recipe.strict
	if in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: id.name, Binary: "$libdir/hstore", HasBinary: true}) ||
		in.p.Installed != hstoreRoutineDeclaration(in.slot) ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil {
		return id, false
	}
	// Independently surviving declarations only depend on the types in their
	// signature and result, not on the rest of the installed index recipe.
	var baseID, keyID sqltype.ID
	if recipe.result == 0 && !recipe.keyResult() || strings.Contains(recipe.signature, "hstore") {
		base, err := hstoreInstalledType(in.v, in.ext, HstoreTypeSlot)
		if err != nil {
			return id, false
		}
		baseID = base.SQLType.ID()
	}
	if recipe.keyResult() || strings.Contains(recipe.signature, "$key") {
		base, err := hstoreInstalledType(in.v, in.ext, HstoreGistKeyTypeSlot)
		if err != nil || !base.SQLType.IsGhstore() {
			return id, false
		}
		keyID = base.SQLType.ID()
	}
	id.signature, id.result = recipe.declaration(baseID, keyID)
	return id, true
}

func hstoreRelease(v catalog.Read, installation *catalog.Installation) bool {
	if !installation.Valid() || installation.Implementation != StockHstore || installation.Provider != "hstore" ||
		installation.Version != StockHstore.control.Version || len(installation.Members) != HstoreMemberCount {
		return false
	}
	ext, active := v.Extension(installation.Cohort)
	return !active || ext.Installation == installation
}

func hstoreInstalledType(v catalog.Read, installation *catalog.Installation, slot int) (*catalog.Type, error) {
	base, ok := v.Type(installation.Members[slot])
	if !ok || base.SQLType == nil || base.Namespace() == (ids.ObjectAddress{}) || !hstoreRecipeDeclaration(base, installation, slot) {
		return nil, fmt.Errorf("stuntgres: missing installed hstore type declaration")
	}
	if err := ValidateTypeOrigin(v, base); err != nil {
		return nil, err
	}
	if err := catalog.ValidateExtensionMembership(v, base); err != nil {
		return nil, err
	}
	return base, nil
}

// hstore has a single released installation recipe. Equal allocated addresses
// in another engine do not make its declarations part of the local recipe.
func hstoreRecipeDeclaration(d catalog.Descriptor, installation *catalog.Installation, slot int) bool {
	origin := catalog.DescriptorOrigin(d)
	return origin.Valid(d.Address()) && origin.Installation == installation && origin.Declaration == slot
}

const (
	hstoreGINComparatorOID  ids.OID = 360
	hstoreBuiltinComparator         = -1
)

type hstoreSearchSupport struct {
	routine    int // zero is absent
	classOwned bool
}

func (s hstoreSearchSupport) function(members []ids.ObjectAddress) ids.OID {
	if s.routine == hstoreBuiltinComparator {
		return hstoreGINComparatorOID
	}
	return members[s.routine].ObjectID
}

func (s hstoreSearchSupport) owner(class *catalog.OperatorClass) ids.ObjectAddress {
	if s.classOwned {
		return class.Address()
	}
	return ids.ObjectAddress{}
}

type hstoreSearchClass struct {
	familySlot, classSlot int
	method                ids.OID
	native                catalog.NativeAccessMethod
	name                  string
	support               [11]hstoreSearchSupport
}

var hstoreSearchClasses = [...]hstoreSearchClass{
	{
		familySlot: HstoreGistFamilySlot, classSlot: HstoreGistClassSlot,
		method: 783, native: catalog.GistAccessMethod, name: "gist_hstore_ops",
		support: [11]hstoreSearchSupport{
			1:  {hstoreGistConsistentSlot, true},
			2:  {hstoreGistUnionSlot, true},
			3:  {hstoreGistCompressSlot, false},
			4:  {hstoreGistDecompressSlot, false},
			5:  {hstoreGistPenaltySlot, true},
			6:  {hstoreGistPicksplitSlot, true},
			7:  {hstoreGistSameSlot, true},
			10: {HstoreGistOptionsSlot, false},
		},
	},
	{
		familySlot: HstoreGinFamilySlot, classSlot: HstoreGinClassSlot,
		method: 2742, native: catalog.GinAccessMethod, name: "gin_hstore_ops",
		support: [11]hstoreSearchSupport{
			1: {hstoreBuiltinComparator, false},
			2: {hstoreGinExtractSlot, true},
			3: {hstoreGinQuerySlot, true},
			4: {hstoreGinConsistentSlot, false},
		},
	},
}

func (s *hstoreSearchClass) storage(key ids.OID) ids.OID {
	if s.native == catalog.GistAccessMethod {
		return key
	}
	return ids.OID(sqltype.Text)
}

var hstoreSearchStrategies = [4]struct {
	number                   int16
	operatorSlot, backerSlot int
	right                    ids.OID // zero uses the installed hstore type
}{
	{7, hstoreContainsOperatorSlot, HstoreContainsSlot, 0},
	{9, hstoreExistsOperatorSlot, HstoreExistsSlot, 25},
	{10, hstoreExistsAnyOperatorSlot, HstoreExistsAnySlot, 1009},
	{11, hstoreExistsAllOperatorSlot, HstoreExistsAllSlot, 1009},
}

// HstoreSearchBindings holds the current catalog rows of a genuine released
// GiST or GIN class. Support is indexed by slot; Search is ordered 7/9/10/11.
type HstoreSearchBindings struct {
	Support [11]*catalog.OperatorFamilySupport
	Search  [4]*catalog.OperatorFamilyOperator
}

// HstoreRecipeFamilyMember reports rows reconstructed by CREATE EXTENSION,
// rather than independently created ALTER OPERATOR FAMILY additions.
func HstoreRecipeFamilyMember(v catalog.Read, family *catalog.OperatorFamily, d catalog.Descriptor) bool {
	installation, ok := catalog.OriginInstallation(family)
	if !ok || !hstoreRelease(v, installation) {
		return false
	}
	input := installation.Members[HstoreTypeSlot].ObjectID
	for i := range hstoreSearchClasses {
		recipe := &hstoreSearchClasses[i]
		if family.Origin.Declaration != recipe.familySlot {
			continue
		}
		switch m := d.(type) {
		case *catalog.OperatorFamilySupport:
			if m.Left != input || m.Right != input || m.Number <= 0 || int(m.Number) >= len(recipe.support) {
				return false
			}
			support := recipe.support[m.Number]
			return support.routine != 0 && m.Function == support.function(installation.Members)
		case *catalog.OperatorFamilyOperator:
			for _, strategy := range &hstoreSearchStrategies {
				right := strategy.right
				if right == 0 {
					right = input
				}
				if m.Left == input && m.Right == right && m.Number == strategy.number && m.Purpose == 's' &&
					m.Operator == installation.Members[strategy.operatorSlot].ObjectID {
					return true
				}
			}
		}
		return false
	}
	switch family.Origin.Declaration {
	case HstoreBtreeFamilySlot:
		return catalog.OperatorFamilyMemberOwner(d) == installation.Members[HstoreBtreeClassSlot]
	case HstoreHashFamilySlot:
		if catalog.OperatorFamilyMemberOwner(d) == installation.Members[HstoreHashClassSlot] {
			return true
		}
		m, ok := d.(*catalog.OperatorFamilySupport)
		return ok && m.Left == input && m.Right == input && m.Number == 2 &&
			m.Function == installation.Members[HstoreComparisonProcedureStart+8].ObjectID
	}
	return false
}

// HstoreMissingOptionalSupport returns loose recipe rows that were deleted
// independently of their still surviving declarations.
func HstoreMissingOptionalSupport(v catalog.Read, installation *catalog.Installation) [2]catalog.OperatorFamilySupport {
	var missing [2]catalog.OperatorFamilySupport
	if !hstoreRelease(v, installation) {
		return missing
	}
	input, err := hstoreInstalledType(v, installation, HstoreTypeSlot)
	if err != nil {
		return missing
	}
	inputOID := input.Address().ObjectID
	for i, spec := range [...]struct {
		family, routine int
		number          int16
	}{
		{HstoreGistFamilySlot, HstoreGistOptionsSlot, 10},
		{HstoreHashFamilySlot, HstoreComparisonProcedureStart + 8, 2},
	} {
		family, ok := v.OperatorFamily(installation.Members[spec.family])
		if !ok || !hstoreRecipeDeclaration(family, installation, spec.family) {
			continue
		}
		procedure, ok := v.Procedure(installation.Members[spec.routine])
		if !ok || !hstoreRecipeDeclaration(procedure, installation, spec.routine) {
			continue // Normal declaration retirement cascades to this row.
		}
		familyOID := family.Address().ObjectID
		if _, ok := v.FamilySupport(familyOID, inputOID, inputOID, spec.number); !ok {
			missing[i] = catalog.OperatorFamilySupport{
				Family: familyOID, Left: inputOID, Right: inputOID, Number: spec.number,
			}
		}
	}
	return missing
}

// HstoreSearchClassBindings authenticates selected rows through released
// provenance. Other operator-family entries do not supply these operations.
func HstoreSearchClassBindings(v catalog.Read, class *catalog.OperatorClass) (HstoreSearchBindings, error) {
	return hstoreSearchClassBindings(v, class, false)
}

func hstoreSearchClassBindings(v catalog.Read, class *catalog.OperatorClass, pristine bool) (HstoreSearchBindings, error) {
	invalid := func() (HstoreSearchBindings, error) {
		return HstoreSearchBindings{}, fmt.Errorf("stuntgres: invalid installed hstore search class binding")
	}
	if class == nil || v.CatalogOwner() == nil {
		return invalid()
	}
	installation, ok := catalog.OriginInstallation(class)
	if !ok || !hstoreRelease(v, installation) || (catalog.OperatorClassProvider{}).Validate(v, class) != nil {
		return invalid()
	}
	var recipe *hstoreSearchClass
	for i := range hstoreSearchClasses {
		if hstoreSearchClasses[i].classSlot == class.Origin.Declaration {
			recipe = &hstoreSearchClasses[i]
			break
		}
	}
	if recipe == nil || class.Method != recipe.method || !class.Default || class.Family != installation.Members[recipe.familySlot].ObjectID {
		return invalid()
	}
	method, ok := v.AccessMethod(class.Method)
	if !ok || method.Native != recipe.native {
		return invalid()
	}
	if err := (catalog.AccessMethodProvider{}).Validate(v, method); err != nil {
		return HstoreSearchBindings{}, err
	}
	base, err := hstoreInstalledType(v, installation, HstoreTypeSlot)
	if err != nil {
		return HstoreSearchBindings{}, err
	}
	input := base.Address().ObjectID
	text, textOK := v.LookupType(sqltype.Text)
	keys, keysOK := v.LookupType(1009)
	if !textOK || text == nil || text.ID() != sqltype.Text || !text.Concrete() || !text.IsBuiltin() ||
		!keysOK || keys == nil || keys.ID() != 1009 || !keys.Concrete() || !keys.IsBuiltin() || !keys.IsArray() || keys.Element() != text {
		return invalid()
	}
	var key ids.OID
	if recipe.native == catalog.GistAccessMethod {
		storage, err := hstoreInstalledType(v, installation, HstoreGistKeyTypeSlot)
		if err != nil {
			return HstoreSearchBindings{}, err
		}
		key = storage.Address().ObjectID
	}
	if class.InputType != input || class.StorageType != recipe.storage(key) {
		return invalid()
	}
	family, ok := v.OperatorFamily(installation.Members[recipe.familySlot])
	if !ok || family.Method != class.Method || !hstoreRecipeDeclaration(family, installation, recipe.familySlot) {
		return invalid()
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.OperatorFamilyClassID}).Validate(v, family); err != nil {
		return HstoreSearchBindings{}, err
	}

	var bindings HstoreSearchBindings
	for number, support := range &recipe.support {
		if support.routine == 0 {
			continue
		}
		function := support.function(installation.Members)
		member, ok := v.FamilySupport(class.Family, input, input, int16(number))
		if !ok && !pristine && support.routine == HstoreGistOptionsSlot {
			continue
		}
		if function == 0 || !ok || member.Family != class.Family || member.Left != input || member.Right != input || member.Number != int16(number) ||
			member.Function != function || member.InternalOwner != support.owner(class) || !member.CatalogVisible {
			return invalid()
		}
		if err := (catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(v, member); err != nil {
			return HstoreSearchBindings{}, err
		}
		procedure, ok := v.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: function})
		if !ok {
			return invalid()
		}
		if support.routine == hstoreBuiltinComparator {
			if err := validateHstoreGINComparator(v, procedure); err != nil {
				return HstoreSearchBindings{}, err
			}
		} else {
			if !hstoreRecipeDeclaration(procedure, installation, support.routine) {
				return invalid()
			}
			if err := StockHstore.ValidateProcedure(v, procedure); err != nil {
				return HstoreSearchBindings{}, err
			}
		}
		bindings.Support[number] = member
	}
	for i, strategy := range &hstoreSearchStrategies {
		right := strategy.right
		if right == 0 {
			right = input
		}
		operator, ok := v.Operator(installation.Members[strategy.operatorSlot])
		if !ok || !hstoreRecipeDeclaration(operator, installation, strategy.operatorSlot) || operator.Left != input || operator.Right != right ||
			operator.Result != ids.OID(sqltype.Bool) || operator.Function != installation.Members[strategy.backerSlot].ObjectID {
			return invalid()
		}
		if err := ValidateProviderHeader(v, operator, ids.OperatorClassID); err != nil {
			return HstoreSearchBindings{}, err
		}
		if err := catalog.ValidateInstalledClassOrigin(v, operator); err != nil {
			return HstoreSearchBindings{}, err
		}
		procedure, ok := v.Procedure(installation.Members[strategy.backerSlot])
		if !ok || !hstoreRecipeDeclaration(procedure, installation, strategy.backerSlot) {
			return invalid()
		}
		member, ok := v.FamilyOperator(class.Family, input, right, strategy.number, 's')
		if !ok || member.Family != class.Family || member.Left != input || member.Right != right || member.Number != strategy.number ||
			member.Operator != operator.Address().ObjectID || member.Method != class.Method || member.SortFamily != 0 || member.InternalOwner != (ids.ObjectAddress{}) {
			return invalid()
		}
		if err := ValidateProviderHeader(v, member, ids.AccessMethodOperatorClassID); err != nil {
			return HstoreSearchBindings{}, err
		}
		bindings.Search[i] = member
	}
	if pristine {
		for _, d := range v.Descriptors() {
			switch member := d.(type) {
			case *catalog.OperatorFamilySupport:
				if member.Family == class.Family && (member.Number <= 0 || int(member.Number) >= len(bindings.Support) || bindings.Support[member.Number] != member) {
					return invalid()
				}
			case *catalog.OperatorFamilyOperator:
				if member.Family == class.Family && member != bindings.Search[0] && member != bindings.Search[1] && member != bindings.Search[2] && member != bindings.Search[3] {
					return invalid()
				}
			}
		}
	}
	return bindings, nil
}

func validateHstoreGINComparator(v catalog.Read, procedure *catalog.Procedure) error {
	identity, _ := catalog.BuiltinRoutineIdentityByOID(hstoreGINComparatorOID)
	provider := v.CatalogOwner().Provider(ids.ProcedureClassID)
	if provider == nil || procedure.Builtin == nil || procedure.Builtin.Identity != identity || procedure.Implementation != nil ||
		procedure.Origin != nil || procedure.Extension != (ids.ObjectAddress{}) || procedure.RoutineDefinition() != nil ||
		procedure.SQL != nil || procedure.Host != nil || procedure.HostHandler != nil || procedure.HostConversion != nil || procedure.Foreign != nil ||
		procedure.Signature != "25,25" || procedure.Result != ids.OID(sqltype.Int4) || procedure.RoutineKind != catalog.FunctionRoutine ||
		!procedure.Strict || procedure.Volatility != expr.Immutable || procedure.ReturnsSet() {
		return fmt.Errorf("stuntgres: invalid hstore GIN comparator declaration")
	}
	return provider.Validate(v, procedure)
}

func stageHstoreSearchClasses(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, input, key ids.OID) error {
	for i := range hstoreSearchClasses {
		recipe := &hstoreSearchClasses[i]
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		family := &catalog.OperatorFamily{
			ObjectAddress:   ext.Members[recipe.familySlot],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      recipe.name,
			Method:          recipe.method,
			Owner:           owner,
		}
		if err := stage.Create(family); err != nil {
			return err
		}
		revision, err = stage.Revision()
		if err != nil {
			return err
		}
		class := &catalog.OperatorClass{
			ObjectAddress:   ext.Members[recipe.classSlot],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      recipe.name,
			Owner:           owner,
			Method:          recipe.method,
			Family:          family.Address().ObjectID,
			InputType:       input,
			StorageType:     recipe.storage(key),
			Default:         true,
		}
		if err := stage.Create(class); err != nil {
			return err
		}
		for _, strategy := range &hstoreSearchStrategies {
			oid, err := stage.AllocateOID()
			if err != nil {
				return err
			}
			revision, err := stage.Revision()
			if err != nil {
				return err
			}
			right := strategy.right
			if right == 0 {
				right = input
			}
			if err := stage.Create(&catalog.OperatorFamilyOperator{
				ObjectAddress:  ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: oid},
				ObjectRevision: revision,
				Family:         class.Family,
				Left:           input,
				Right:          right,
				Operator:       ext.Members[strategy.operatorSlot].ObjectID,
				Method:         class.Method,
				Number:         strategy.number,
				Purpose:        's',
			}); err != nil {
				return err
			}
		}
		for number, support := range &recipe.support {
			if support.routine == 0 {
				continue
			}
			function := support.function(ext.Members)
			oid, err := stage.AllocateOID()
			if err != nil {
				return err
			}
			revision, err := stage.Revision()
			if err != nil {
				return err
			}
			// The released GIN hard slots (2/3) are owned by this stock
			// class; unrelated SQL family DDL retains its existing policy.
			if err := stage.Create(&catalog.OperatorFamilySupport{
				ObjectAddress:  ids.ObjectAddress{ClassID: ids.AccessMethodProcedureClassID, ObjectID: oid},
				ObjectRevision: revision,
				Family:         class.Family,
				Left:           input,
				Right:          input,
				Function:       function,
				InternalOwner:  support.owner(class),
				Number:         int16(number),
				CatalogVisible: true,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}
