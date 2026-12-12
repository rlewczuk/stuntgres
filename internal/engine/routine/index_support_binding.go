package routine

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// BindClassSupport captures actual members from one immutable catalog view.
// The current descriptor is the sole authority for class and family identity.
func BindClassSupport(view catalog.Read, class sqltype.IndexClass) (sqltype.IndexClass, error) {
	return bindCurrentClassSupport(view, class, nil)
}

func bindCurrentClassSupport(view catalog.Read, class sqltype.IndexClass, btreeGiST *extension.BtreeGiSTBindings) (sqltype.IndexClass, error) {
	method, ok := view.AccessMethod(ids.OID(class.MethodOID()))
	if !ok {
		return class, fmt.Errorf("stuntgres: unavailable index access method")
	}
	return bindClassSupport(view, class, method, btreeGiST)
}

func bindClassSupport(view catalog.Read, class sqltype.IndexClass, method *catalog.AccessMethod, btreeGiST *extension.BtreeGiSTBindings) (sqltype.IndexClass, error) {
	fact, found := view.OperatorClass(ids.OID(class.OID()))
	if !found {
		return class, sqlstate.New("0A000", "index operator class is unsupported")
	}
	if class.MethodOID() != uint32(fact.Method) || class.FamilyOID() != uint32(fact.Family) {
		return class, fmt.Errorf("stuntgres: inconsistent index operator class identity")
	}
	current, ok := view.IndexClassForMethod(fact.Address().ObjectID, method)
	if !ok {
		return class, fmt.Errorf("stuntgres: unavailable index operator class")
	}
	if !class.SameIdentity(current) {
		return class, fmt.Errorf("stuntgres: inconsistent index operator class capture")
	}
	captured := class
	class = current
	family, ok := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: fact.Family})
	if !ok || family.Method != fact.Method {
		return class, fmt.Errorf("stuntgres: invalid index family method")
	}
	if hasBtreeGiSTOrigin(fact) {
		binding, err := extension.BtreeGiSTClassBindings(view, fact)
		if btreeGiST != nil {
			*btreeGiST = binding
		}
		return class, err
	}
	if err := extension.ValidateSegGiSTClassBindings(view, fact, family); err != nil {
		return class, err
	}
	if class.IsGin() {
		if err := (catalog.AccessMethodProvider{}).Validate(view, method); err != nil {
			return class, err
		}
		return bindGinSupport(view, class, captured, fact, family)
	}
	if class.IsGiST() && isHstoreSearchClass(view, fact) {
		if _, err := extension.HstoreSearchClassBindings(view, fact); err != nil {
			return class, err
		}
	}
	if class.IsBloom() {
		if err := extension.ValidateBloomClassBindings(view, fact); err != nil {
			return class, err
		}
	}
	if class.IsSPGiST() {
		supported := false
		switch sqltype.ID(class.InputOID()) {
		case sqltype.Inet, sqltype.Point, sqltype.Box, sqltype.Polygon, sqltype.Text, sqltype.AnyRange:
			supported = true
		default:
			if input, exists := view.LookupType(sqltype.ID(class.InputOID())); exists {
				supported = input.BaseType().IsRange()
			}
		}
		if !supported {
			return class, sqlstate.New("0A000", "index operator class is unsupported")
		}
	}
	if class.IsGiST() {
		if err := extension.ValidateCubeGiSTClassBindings(view, fact, family); err != nil {
			return class, err
		}
		if pgTrgmInstalledIndexClass(fact) {
			if err := (catalog.AccessMethodProvider{}).Validate(view, method); err != nil {
				return class, err
			}
			if _, err := extension.PgTrgmClassBindings(view, fact); err != nil {
				return class, err
			}
		}
		if err := extension.ValidateLtreeGiSTClassBindings(view, fact, family); err != nil {
			return class, err
		}
		if err := extension.ValidateIntarrayGiSTClassBindings(view, fact, family); err != nil {
			return class, err
		}
	}
	if class.IsGiST() || class.IsSPGiST() {
		return class, nil
	}
	if class.IsBrin() {
		if !sqltype.BrinMinmaxIdentity(class) {
			return class, sqlstate.New("0A000", "index operator class is unsupported")
		}
		for slot := 1; slot <= 4; slot++ {
			member, ok := view.FamilySupport(fact.Family, fact.InputType, fact.InputType, int16(slot))
			if !ok || member.Revision() == 0 {
				return class, fmt.Errorf("stuntgres: missing BRIN summary support")
			}
			proc, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function})
			if !ok || proc.BrinSupport != uint8(slot) || catalog.ValidateBrinSupport(proc) != nil {
				return class, fmt.Errorf("stuntgres: invalid BRIN summary support")
			}
			class = class.WithSupport(
				slot,
				sqltype.IndexSupport{
					Class:           uint32(fact.Address().ObjectID),
					Family:          uint32(fact.Family),
					Member:          uint32(member.Address().ObjectID),
					Routine:         uint32(member.Function),
					Left:            uint32(member.Left),
					Right:           uint32(member.Right),
					Revision:        uint64(member.Revision()),
					ClassRevision:   uint64(fact.Revision()),
					FamilyRevision:  uint64(family.Revision()),
					RoutineRevision: uint64(proc.Revision()),
				},
			)
		}
		for strategy := int16(1); strategy <= 5; strategy++ {
			if _, ok := view.FamilyOperator(fact.Family, fact.InputType, fact.InputType, strategy, 's'); !ok {
				return class, fmt.Errorf("stuntgres: missing BRIN minmax strategy")
			}
		}
		return class, nil
	}
	slots := 1
	if class.IsHash() {
		slots = 2
	}
	for slot := 1; slot <= slots; slot++ {
		if slot == 2 && fact.Origin.Valid(fact.Address()) && fact.Origin.Installation.Implementation == extension.StockHstore &&
			fact.Origin.Declaration == extension.HstoreHashClassSlot {
			// Slot 2 is a loose member. Ordinary hash uses slot 1; callers
			// selecting extended hashing still require the slot-2 capture.
			if _, ok := view.FamilySupport(fact.Family, fact.InputType, fact.InputType, 2); !ok {
				break
			}
		}
		support, err := selectNativeIndexSupport(view, uint32(fact.Family), uint32(fact.InputType), uint32(fact.InputType), int16(slot))
		if err != nil {
			return class, err
		}
		if support.Provider == sqltype.CubeIndexSupport || support.Provider == sqltype.IsnIndexSupport {
			member, _ := view.FamilySupport(fact.Family, fact.InputType, fact.InputType, int16(slot))
			if member == nil || member.InternalOwner != fact.Address() || !fact.Origin.Valid(fact.Address()) {
				return class, fmt.Errorf("stuntgres: cube support requires its installed class")
			}
		}
		if support.Provider == sqltype.HstoreIndexSupport {
			installation, ok := catalog.OriginInstallation(fact)
			declaration := extension.HstoreBtreeClassSlot
			if class.IsHash() {
				declaration = extension.HstoreHashClassSlot
			}
			if !ok || installation.Implementation != extension.StockHstore || fact.Origin.Declaration != declaration {
				return class, fmt.Errorf("stuntgres: hstore support requires its installed class")
			}
		}
		if support.Provider == sqltype.LtreeIndexSupport {
			member, _ := view.FamilySupport(fact.Family, fact.InputType, fact.InputType, int16(slot))
			owner := fact.Address()
			if class.IsHash() && slot == 2 {
				owner = ids.ObjectAddress{}
			}
			if member == nil || member.InternalOwner != owner || !fact.Origin.Valid(fact.Address()) {
				return class, fmt.Errorf("stuntgres: ltree support requires its installed class/family")
			}
		}
		support.Class = uint32(fact.Address().ObjectID)
		support.ClassRevision = uint64(fact.Revision())
		class = class.WithSupport(slot, support)
	}
	return class, nil
}

func BindIndexOrdering(view catalog.Read, usage sqltype.Usage, class sqltype.IndexClass) (sqltype.IndexComparison, error) {
	class, err := BindClassSupport(view, class)
	if err != nil {
		return sqltype.IndexComparison{}, err
	}
	return sqltype.BindIndexOrdering(usage, class)
}

// BindCapturedIndexOrdering retains the genuine source operation for stored
// SortKey transport; the ordinary index execution path needs only the kernel.
func BindCapturedIndexOrdering(
	view catalog.Read,
	usage sqltype.Usage,
	class sqltype.IndexClass,
) (sqltype.IndexComparison, *catalog.CapturedIndexOrdering, error) {
	class, err := BindClassSupport(view, class)
	if err != nil {
		return sqltype.IndexComparison{}, nil, err
	}
	kernel, err := sqltype.BindIndexOrdering(usage, class)
	if err != nil {
		return sqltype.IndexComparison{}, nil, err
	}
	capture, err := catalog.CaptureIndexOrdering(view, usage, class, kernel)
	return kernel, capture, err
}
func BindPartitionHash(view catalog.Read, usage sqltype.Usage, class sqltype.IndexClass) (sqltype.PartitionHash, error) {
	class, err := BindClassSupport(view, class)
	if err != nil {
		return sqltype.PartitionHash{}, err
	}
	return sqltype.BindPartitionHash(usage, class)
}

func selectNativeIndexSupport(view catalog.Read, family, left, right uint32, slot int16) (sqltype.IndexSupport, error) {
	member, ok := view.FamilySupport(ids.OID(family), ids.OID(left), ids.OID(right), slot)
	if !ok {
		return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: missing registered index support")
	}
	if member.Family != ids.OID(family) || member.Left != ids.OID(left) || member.Right != ids.OID(right) || member.Number != slot || member.Revision() == 0 {
		return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: inconsistent index support member")
	}
	proc, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function})
	if ok && extension.IsnProviderOf(proc) == extension.StockIsn {
		if err := extension.StockIsn.ValidateProcedure(view, proc); err != nil {
			return sqltype.IndexSupport{}, err
		}
		installation := proc.Origin.Installation
		role := proc.Origin.Declaration - extension.IsnSupportStart
		if role < 0 || role >= 8 || slot != 1 || left != right {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid ISN support slot")
		}
		fact, exists := view.OperatorFamily(installation.Members[extension.IsnFamilySlot])
		class, classOK := view.OperatorClass(installation.Members[extension.IsnClassStart+role].ObjectID)
		if !exists ||
			!classOK ||
			fact.Address().ObjectID != ids.OID(family) ||
			class.InputType != ids.OID(left) ||
			member.InternalOwner != class.Address() ||
			!catalog.SameInstallation(class, installation) {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid ISN support class")
		}
		if err := extension.ValidateIsnClassBindings(view, class); err != nil {
			return sqltype.IndexSupport{}, err
		}
		return sqltype.IndexSupport{
			Provider:        sqltype.IsnIndexSupport,
			Family:          family,
			Member:          uint32(member.Address().ObjectID),
			Routine:         uint32(member.Function),
			Left:            left,
			Right:           right,
			Revision:        uint64(member.Revision()),
			FamilyRevision:  uint64(fact.Revision()),
			RoutineRevision: uint64(proc.Revision()),
		}, nil
	}
	if ok && extension.LtreeProviderOf(proc) == extension.StockLtree {
		if err := extension.StockLtree.ValidateProcedure(view, proc); err != nil {
			return sqltype.IndexSupport{}, err
		}
		installation, exists := catalog.OriginInstallation(proc)
		if !exists || installation.Implementation != extension.StockLtree || len(installation.Members) != extension.LtreeMemberCount {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: missing ltree support installation")
		}
		fact, exists := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: ids.OID(family)})
		if !exists || left != right || !catalog.SameInstallation(fact, installation) {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid ltree support family")
		}
		fs, cs, kind := extension.LtreeBtreeFamilySlot, extension.LtreeBtreeClassSlot, 6
		if fact.Method == 405 && (slot == 1 || slot == 2) {
			fs, cs, kind = extension.LtreeHashFamilySlot, extension.LtreeHashClassSlot, 6+int(slot)
		} else if fact.Method != 403 || slot != 1 {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid ltree support slot")
		}
		class, exists := view.OperatorClass(installation.Members[cs].ObjectID)
		owner := ids.ObjectAddress{}
		if exists && !(fact.Method == 405 && slot == 2) {
			owner = class.Address()
		}
		if !exists ||
			!catalog.SameInstallation(class, installation) ||
			installation.Members[fs] != fact.Address() ||
			member.InternalOwner != owner ||
			class.Family != ids.OID(family) ||
			class.InputType != ids.OID(left) ||
			class.Method != fact.Method ||
			installation.Members[extension.LtreeComparisonProcedureStart+kind] != proc.Address() {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid installed ltree support class")
		}
		if err := catalog.ValidateInstalledClassOrigin(view, fact); err != nil {
			return sqltype.IndexSupport{}, err
		}
		if err := extension.ValidateLtreeClassBindings(view, class); err != nil {
			return sqltype.IndexSupport{}, err
		}
		if err := (catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(view, member); err != nil {
			return sqltype.IndexSupport{}, err
		}
		return sqltype.IndexSupport{
			Provider:        sqltype.LtreeIndexSupport,
			Family:          family,
			Member:          uint32(member.Address().ObjectID),
			Routine:         uint32(member.Function),
			Left:            left,
			Right:           right,
			Revision:        uint64(member.Revision()),
			FamilyRevision:  uint64(fact.Revision()),
			RoutineRevision: uint64(proc.Revision()),
		}, nil
	}
	if ok && extension.HstoreProviderOf(proc) == extension.StockHstore {
		if err := extension.StockHstore.ValidateProcedure(view, proc); err != nil {
			return sqltype.IndexSupport{}, err
		}
		installation, exists := catalog.OriginInstallation(proc)
		if !exists || installation.Implementation != extension.StockHstore || len(installation.Members) != extension.HstoreMemberCount {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: missing hstore support installation")
		}
		fact, exists := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: ids.OID(family)})
		if !exists || left != right || !catalog.SameInstallation(fact, installation) {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid hstore support family")
		}
		fs, cs, kind := extension.HstoreBtreeFamilySlot, extension.HstoreBtreeClassSlot, 6
		if fact.Method == 405 && (slot == 1 || slot == 2) {
			fs, cs, kind = extension.HstoreHashFamilySlot, extension.HstoreHashClassSlot, 6+int(slot)
		} else if fact.Method != 403 || slot != 1 {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid hstore support slot")
		}
		class, exists := view.OperatorClass(installation.Members[cs].ObjectID)
		owner := ids.ObjectAddress{}
		if exists && !(fact.Method == 405 && slot == 2) {
			owner = class.Address()
		}
		if !exists ||
			!catalog.SameInstallation(class, installation) ||
			installation.Members[fs] != fact.Address() ||
			member.InternalOwner != owner ||
			class.Family != ids.OID(family) ||
			class.InputType != ids.OID(left) ||
			class.Method != fact.Method ||
			installation.Members[extension.HstoreComparisonProcedureStart+kind] != proc.Address() {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid installed hstore support class")
		}
		if err := catalog.ValidateInstalledClassOrigin(view, fact); err != nil {
			return sqltype.IndexSupport{}, err
		}
		if err := catalog.ValidateInstalledClassOrigin(view, class); err != nil {
			return sqltype.IndexSupport{}, err
		}
		if err := (catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(view, member); err != nil {
			return sqltype.IndexSupport{}, err
		}
		return sqltype.IndexSupport{
			Provider:        sqltype.HstoreIndexSupport,
			Family:          family,
			Member:          uint32(member.Address().ObjectID),
			Routine:         uint32(member.Function),
			Left:            left,
			Right:           right,
			Revision:        uint64(member.Revision()),
			FamilyRevision:  uint64(fact.Revision()),
			RoutineRevision: uint64(proc.Revision()),
		}, nil
	}
	var cube catalog.ExtensionImplementation
	if ok && proc.Implementation != nil && view.CatalogOwner() != nil {
		cube = view.CatalogOwner().Extensions["cube"]
	}
	if cube != nil && proc.Implementation == cube {
		installation, exists := catalog.OriginInstallation(proc)
		if !exists || installation.Implementation != cube {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: missing cube support installation")
		}
		symbol, err := extension.ProcedureSymbol(view, proc)
		if err != nil {
			return sqltype.IndexSupport{}, err
		}
		single := strconv.FormatUint(uint64(left), 10)
		fact, exists := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: ids.OID(family)})
		if !exists ||
			fact.Method != 403 ||
			!catalog.SameInstallation(fact, installation) ||
			slot != 1 ||
			left != right ||
			symbol != "cube_cmp" ||
			string(proc.Signature) != single+","+single ||
			proc.Result != 23 ||
			member.InternalOwner.ClassID != ids.OperatorClassCatalogID ||
			member.InternalOwner.ObjectID == 0 ||
			member.InternalOwner.SubID != 0 {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid installed cube support selection")
		}
		class, exists := view.OperatorClass(member.InternalOwner.ObjectID)
		if !exists ||
			class.Family != fact.Address().ObjectID ||
			class.InputType != ids.OID(left) ||
			!catalog.SameInstallation(class, installation) ||
			class.Method != 403 {
			return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid installed cube support class")
		}
		return sqltype.IndexSupport{
			Provider:        sqltype.CubeIndexSupport,
			Family:          family,
			Member:          uint32(member.Address().ObjectID),
			Routine:         uint32(member.Function),
			Left:            left,
			Right:           right,
			Revision:        uint64(member.Revision()),
			FamilyRevision:  uint64(fact.Revision()),
			RoutineRevision: uint64(proc.Revision()),
		}, nil
	}
	if !ok || proc.Builtin == nil {
		return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: index support has no native routine")
	}
	n, ok := sqltype.NativeIndexRoutineByOID(uint32(member.Function))
	result := uint32(23)
	if n.Kind == sqltype.IndexExtendedHashRoutine {
		result = 20
	}
	if !ok ||
		proc.Builtin.Identity.ID != member.Function ||
		proc.Builtin.Identity.Namespace != ids.PGCatalogNamespaceOID ||
		uint32(proc.Result) != result ||
		string(proc.Signature) != n.Signature {
		return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: invalid native index support identity/signature")
	}
	familyDescriptor, exists := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: ids.OID(family)})
	if !exists {
		return sqltype.IndexSupport{}, fmt.Errorf("stuntgres: missing selected support family")
	}
	return sqltype.IndexSupport{
		Family:          family,
		Member:          uint32(member.Address().ObjectID),
		Routine:         uint32(member.Function),
		Left:            left,
		Right:           right,
		Revision:        uint64(member.Revision()),
		FamilyRevision:  uint64(familyDescriptor.Revision()),
		RoutineRevision: uint64(proc.Revision()),
	}, nil
}

func BindIndexForeignKey(view catalog.Read, parent, child sqltype.Usage, class sqltype.IndexClass) (sqltype.IndexForeignKeyComparison, error) {
	class, err := BindClassSupport(view, class)
	if err != nil {
		return sqltype.IndexForeignKeyComparison{}, err
	}
	same := class.Support(1)
	childID := uint32(child.Type.BaseType().ID())
	if child.Type.BaseType().IsEnum() {
		childID = 3500
	}
	var support sqltype.IndexForeignKeySupport
	_, cross := view.FamilyOperator(ids.OID(same.Family), ids.OID(same.Left), ids.OID(childID), 3, 's')
	_, childEquality := view.FamilyOperator(ids.OID(same.Family), ids.OID(childID), ids.OID(childID), 3, 's')
	if cross && childEquality {
		support.Cross, err = selectNativeIndexSupport(view, same.Family, same.Left, childID, 1)
		if err != nil {
			return sqltype.IndexForeignKeyComparison{}, err
		}
		support.Child, err = selectNativeIndexSupport(view, same.Family, childID, childID, 1)
		if err != nil {
			return sqltype.IndexForeignKeyComparison{}, err
		}
		support.Cross.Class, support.Cross.ClassRevision = same.Class, same.ClassRevision
		support.Child.Class, support.Child.ClassRevision = same.Class, same.ClassRevision
	}
	return sqltype.BindIndexForeignKey(parent, child, class, support, view.LookupType)
}

// BindTemporalIndexForeignKey binds a foreign-key column comparison for either
// B-tree or GiST (temporal PERIOD) supporting indexes.
func BindTemporalIndexForeignKey(view catalog.Read, parent, child sqltype.Usage, class sqltype.IndexClass, period bool) (sqltype.IndexForeignKeyComparison, error) {
	if period && !class.IsGiST() {
		return sqltype.IndexForeignKeyComparison{}, sqlstate.New("42704", "could not identify an overlaps operator for foreign key")
	}
	if !class.IsGiST() {
		return BindIndexForeignKey(view, parent, child, class)
	}
	var btreeGiST extension.BtreeGiSTBindings
	class, err := bindCurrentClassSupport(view, class, &btreeGiST)
	if err != nil {
		return sqltype.IndexForeignKeyComparison{}, err
	}
	fact, ok := view.OperatorClass(ids.OID(class.OID()))
	if !ok {
		return sqltype.IndexForeignKeyComparison{}, fmt.Errorf("stuntgres: missing foreign-key operator class")
	}
	if period {
		if fact.InputType != ids.OID(sqltype.AnyRange) && fact.InputType != ids.OID(sqltype.AnyMultirange) {
			return sqltype.IndexForeignKeyComparison{}, sqlstate.New("42704", "could not identify an overlaps operator for foreign key")
		}
		if _, err := BindTemporalKeyOperator(view, parent, class, true); err != nil {
			if d, ok := err.(*sqlstate.Error); ok && d.Code == "42704" {
				return sqltype.IndexForeignKeyComparison{}, sqlstate.New("42704", "could not identify an overlaps operator for foreign key")
			}
			return sqltype.IndexForeignKeyComparison{}, err
		}
		return sqltype.BindGiSTForeignKeyPeriod(parent, child, view.LookupType)
	}
	opUsage := parent.BaseUsage()
	if fact.InputType != 0 && fact.InputType != ids.OID(sqltype.AnyRange) && fact.InputType != ids.OID(sqltype.AnyMultirange) && !opUsage.Type.IsEnum() {
		if inDesc, ok := view.LookupType(sqltype.ID(fact.InputType)); ok && inDesc.Concrete() {
			opUsage = inDesc.Usage()
			opUsage.Collation = parent.Collation
		}
	}
	eqOp, err := BindTemporalKeyOperator(view, opUsage, class, false)
	if err != nil {
		if d, ok := err.(*sqlstate.Error); ok && d.Code == "42704" {
			return sqltype.IndexForeignKeyComparison{}, sqlstate.New("42704", "could not identify an equality operator for foreign key")
		}
		return sqltype.IndexForeignKeyComparison{}, err
	}
	return sqltype.BindGiSTForeignKeyEquality(parent, child, class, eqOp, view.LookupType)
}

func hasBtreeGiSTOrigin(class *catalog.OperatorClass) bool {
	return class.Origin != nil && class.Origin.Installation != nil &&
		class.Origin.Installation.Implementation == extension.StockBtreeGiST
}

var exclusionBuiltinNamespace = ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}

// BindNamedExclusionOperator resolves an exclusion clause against the ordinary
// operator namespaces captured for that clause, including an explicit schema.
func BindNamedExclusionOperator(view catalog.Read, usage sqltype.Usage, class sqltype.IndexClass, raw parser.ObjectName, path []ids.ObjectAddress) (sqltype.ExclusionOperator, error) {
	name := raw.Parts[len(raw.Parts)-1].Text
	if !class.IsGiST() && !class.IsSPGiST() && !slices.Contains(path, exclusionBuiltinNamespace) {
		return sqltype.ExclusionOperator{}, missingExclusionOperator(usage.Type, catalog.ObjectNameText(raw))
	}
	return bindExclusionOperator(view, usage, class, name, raw, path)
}

func missingExclusionOperator(t *sqltype.Descriptor, name string) error {
	d := sqlstate.New("42883", fmt.Sprintf("operator does not exist: %s %s %s", t.DiagnosticName(), name, t.DiagnosticName()))
	d.Hint = "No operator matches the given name and argument types. You might need to add explicit type casts."
	return d
}

func exclusionOperatorSignature(view catalog.Read, operator *catalog.Operator, input *sqltype.Descriptor) string {
	name := operator.Name()
	// PostgreSQL renders these diagnostics after restricting the search path
	// for index work; a selected non-catalog operator is then qualified.
	if operator.Namespace() != exclusionBuiltinNamespace {
		name = catalog.DependencyIdentifier(view.MustNamespace(operator.Namespace()).Name()) + "." + name
	}
	typeName := func(id ids.OID) string {
		if actual, ok := view.LookupType(sqltype.ID(id)); ok {
			return actual.DiagnosticName()
		}
		return input.DiagnosticName()
	}
	return name + "(" + typeName(operator.Left) + "," + typeName(operator.Right) + ")"
}

func exclusionNonmember(signature, family string) error {
	d := sqlstate.New("42809", fmt.Sprintf(`operator %s is not a member of operator family "%s"`, signature, family))
	d.Detail = "The exclusion operator must be related to the index operator class for the constraint."
	return d
}

func selectExclusionOperator(view catalog.Read, path []ids.ObjectAddress, name string, raw parser.ObjectName, input *sqltype.Descriptor) (*catalog.Operator, error) {
	buckets := view.State().OperatorNames().Buckets
	id := ids.OID(input.ID())
	for _, namespace := range path {
		for _, address := range buckets[catalog.OperatorNameKey{Namespace: namespace, Name: name}] {
			if operator, ok := view.Operator(address); ok &&
				operator.Namespace() == namespace && operator.Name() == name &&
				operator.Left == id && operator.Right == id {
				return operator, nil
			}
		}
	}

	// Earlier namespaces mask only identical declared signatures. Resolve
	// before checking binary coercibility: a better overload can need a cast.
	var operators []*catalog.Operator
	var signatures []sqltype.OperatorInputs
	seen := make(map[sqltype.OperatorInputs]struct{})
	for _, namespace := range path {
		for _, address := range buckets[catalog.OperatorNameKey{Namespace: namespace, Name: name}] {
			operator, ok := view.Operator(address)
			if !ok || operator.Namespace() != namespace || operator.Name() != name || operator.Left == 0 {
				continue
			}
			signature := sqltype.OperatorInputs{Left: sqltype.ID(operator.Left), Right: sqltype.ID(operator.Right)}
			if _, masked := seen[signature]; masked {
				continue
			}
			seen[signature] = struct{}{}
			operators = append(operators, operator)
			signatures = append(signatures, signature)
		}
	}
	selected, err := sqltype.ResolveOperatorWithCoercion(signatures, input, input, false, func(source *sqltype.Descriptor, target sqltype.ID) bool {
		typ, ok := view.LookupType(target)
		return ok && catalog.CanCoerce(view, source.Usage(), typ.Usage(), sqltype.Implicit) == nil
	})
	if err == nil {
		operator := operators[selected]
		if binaryExclusionInput(view, input, sqltype.ID(operator.Left)) && binaryExclusionInput(view, input, sqltype.ID(operator.Right)) {
			return operator, nil
		}
	}
	if len(raw.Parts) > 1 {
		name = catalog.ObjectNameText(raw)
	}
	diagnostic, _ := err.(*sqlstate.Error)
	switch {
	case err == nil:
		return nil, sqlstate.New("42883", fmt.Sprintf("operator requires run-time type coercion: %s %s %s", input.DiagnosticName(), name, input.DiagnosticName()))
	case diagnostic != nil && diagnostic.Code == "42725":
		d := sqlstate.New("42725", fmt.Sprintf("operator is not unique: %s %s %s", input.DiagnosticName(), name, input.DiagnosticName()))
		d.Hint = "Could not choose a best candidate operator. You might need to add explicit type casts."
		return nil, d
	default:
		return nil, missingExclusionOperator(input, name)
	}
}

func binaryExclusionInput(view catalog.Read, input *sqltype.Descriptor, target sqltype.ID) bool {
	base := input.BaseType()
	// Polymorphic relabels don't execute a cast or change the datum type.
	switch target {
	case sqltype.Any, sqltype.AnyElement, sqltype.AnyCompatible:
		return true
	case sqltype.AnyArray, sqltype.AnyCompatibleArray:
		return base.IsArray()
	case sqltype.AnyNonArray, sqltype.AnyCompatibleNonArray:
		return !base.IsArray()
	case sqltype.AnyEnum:
		return base.IsEnum()
	case sqltype.AnyRange, sqltype.AnyCompatibleRange:
		return base.IsRange()
	case sqltype.AnyMultirange, sqltype.AnyCompatibleMultirange:
		return base.IsMultirange()
	case sqltype.Record:
		return base.IsComposite()
	case sqltype.RecordArray: // record[]
		return base.IsArray() && base.Element().IsComposite()
	default:
		_, ok := catalog.ImplicitBinaryCast(view, input.ID(), target)
		return ok
	}
}

// BindTemporalKeyOperator resolves the GiST exclusion operator for a temporal
// PRIMARY KEY or UNIQUE (... WITHOUT OVERLAPS) key column using family support
// slot 12 (GetOperatorFromCompareType): COMPARE_EQ (3) for equality keys and
// COMPARE_OVERLAP (7) for the final period key.
func BindTemporalKeyOperator(view catalog.Read, usage sqltype.Usage, class sqltype.IndexClass, overlap bool) (sqltype.ExclusionOperator, error) {
	var btreeGiST extension.BtreeGiSTBindings
	class, err := bindCurrentClassSupport(view, class, &btreeGiST)
	if err != nil {
		return sqltype.ExclusionOperator{}, err
	}
	fact, ok := view.OperatorClass(ids.OID(class.OID()))
	if !ok {
		return sqltype.ExclusionOperator{}, fmt.Errorf("stuntgres: missing temporal key operator class")
	}
	if !class.IsGiST() {
		return sqltype.ExclusionOperator{}, fmt.Errorf("stuntgres: temporal key requires gist operator class")
	}
	cmptype := 3
	label := "equality"
	if overlap {
		cmptype = 7
		label = "overlaps"
	}
	inputName := usage.Type.BaseType().DiagnosticName()
	if actual, ok := view.LookupType(sqltype.ID(fact.InputType)); ok {
		inputName = actual.DiagnosticName()
	}
	var strategy int16
	if support, ok := view.FamilySupport(fact.Family, ids.OID(sqltype.Any), ids.OID(sqltype.Any), 12); ok {
		switch {
		case support.Function == 6347:
			// Built-in gist_translate_cmptype_common unconditionally maps
			// COMPARE_OVERLAP -> 3 (RTOverlapStrategyNumber) and
			// COMPARE_EQ -> 18 (RTEqualStrategyNumber).
			if overlap {
				strategy = 3
			} else {
				strategy = 18
			}
		case hasBtreeGiSTOrigin(fact):
			// Stock btree_gist gist_translate_cmptype_btree.
			if !overlap {
				strategy = 3 // BTEqualStrategyNumber
			}
		}
	}
	if strategy == 0 {
		d := sqlstate.New("42704", fmt.Sprintf("could not identify an %s operator for type %s", label, inputName))
		d.Detail = fmt.Sprintf(`Could not translate compare type %d for operator family "%s" of access method "gist".`, cmptype, class.Family)
		return sqltype.ExclusionOperator{}, d
	}
	row, ok := view.FamilyOperator(fact.Family, fact.InputType, fact.InputType, strategy, 's')
	if !ok {
		d := sqlstate.New("42704", fmt.Sprintf("could not identify an %s operator for type %s", label, inputName))
		d.Detail = fmt.Sprintf(`There is no suitable operator in operator family "%s" for access method "gist".`, class.Family)
		return sqltype.ExclusionOperator{}, d
	}
	operator, ok := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: row.Operator})
	if !ok {
		return sqltype.ExclusionOperator{}, fmt.Errorf("stuntgres: missing temporal key operator %d", row.Operator)
	}
	if hasBtreeGiSTOrigin(fact) {
		if int(strategy) <= len(btreeGiST.Search) && btreeGiST.Search[strategy-1] == row.Operator {
			if err := (OperatorProvider{}).Validate(view, operator); err != nil {
				return sqltype.ExclusionOperator{}, err
			}
			return sqltype.BindBtreeGiSTExclusion(usage, class, strategy, uint32(row.Address().ObjectID))
		}
		d := sqlstate.New("42704", fmt.Sprintf("could not identify an %s operator for type %s", label, inputName))
		d.Detail = fmt.Sprintf(`There is no suitable operator in operator family "%s" for access method "gist".`, class.Family)
		return sqltype.ExclusionOperator{}, d
	}
	return sqltype.BindExclusionOperator(usage, class, operator.Name(), uint32(row.Address().ObjectID))
}

// BindExclusionOperator rebinds a stored builtin operator, or the builtin
// equality required by a partition key, without consulting session settings.
func BindExclusionOperator(view catalog.Read, usage sqltype.Usage, class sqltype.IndexClass, name string) (sqltype.ExclusionOperator, error) {
	path := [...]ids.ObjectAddress{exclusionBuiltinNamespace}
	return bindExclusionOperator(view, usage, class, name, parser.ObjectName{}, path[:])
}

func bindExclusionOperator(view catalog.Read, usage sqltype.Usage, class sqltype.IndexClass, name string, raw parser.ObjectName, path []ids.ObjectAddress) (sqltype.ExclusionOperator, error) {
	var btreeGiST extension.BtreeGiSTBindings
	class, err := bindCurrentClassSupport(view, class, &btreeGiST)
	if err != nil {
		return sqltype.ExclusionOperator{}, err
	}
	fact, ok := view.OperatorClass(ids.OID(class.OID()))
	if !ok {
		return sqltype.ExclusionOperator{}, fmt.Errorf("stuntgres: missing exclusion operator class")
	}
	t := usage.Type.BaseType()
	if class.IsGiST() || class.IsSPGiST() {
		if name == "!=" {
			name = "<>"
		}
		selected, err := selectExclusionOperator(view, path, name, raw, usage.Type)
		if err != nil {
			return sqltype.ExclusionOperator{}, err
		}
		if selected.Commutator != selected.Address().ObjectID {
			d := sqlstate.New("42809", "operator "+exclusionOperatorSignature(view, selected, t)+" is not commutative")
			d.Detail = "Only commutative operators can be used in exclusion constraints."
			return sqltype.ExclusionOperator{}, d
		}
		if hasBtreeGiSTOrigin(fact) {
			var strategy int16
			switch name {
			case "=":
				strategy = 3
			case "<>":
				strategy = 6
			}
			// Loose family rows can be customized. Only the released seeded
			// operator for this input can authorize the stock typed predicate.
			selectedOID := selected.Address().ObjectID
			if strategy != 0 && selectedOID != 0 && btreeGiST.Search[strategy-1] == selectedOID {
				row, ok := view.FamilyOperator(fact.Family, btreeGiST.SearchInput, btreeGiST.SearchInput, strategy, 's')
				if ok && row.Operator == selectedOID {
					if err := (OperatorProvider{}).Validate(view, selected); err != nil {
						return sqltype.ExclusionOperator{}, err
					}
					return sqltype.BindBtreeGiSTExclusion(usage, class, strategy, uint32(row.Address().ObjectID))
				}
			}
			return sqltype.ExclusionOperator{}, exclusionNonmember(exclusionOperatorSignature(view, selected, t), class.Family)
		}
		for _, row := range catalog.OfKind[*catalog.OperatorFamilyOperator](view.Descriptors()) {
			if row.Family != fact.Family ||
				row.Method != fact.Method ||
				row.Left != selected.Left ||
				row.Right != selected.Right ||
				row.Purpose != 's' {
				continue
			}
			if row.Operator != selected.Address().ObjectID || selected.Result != ids.OID(sqltype.Bool) ||
				selected.Namespace() != exclusionBuiltinNamespace {
				continue
			}
			return sqltype.BindExclusionOperator(usage, class, name, uint32(row.Address().ObjectID))
		}
		return sqltype.ExclusionOperator{}, exclusionNonmember(exclusionOperatorSignature(view, selected, t), class.Family)
	}
	// Binary-compatible class admission does not change the logical inputs
	// of a builtin comparison: integer still uses =(integer,integer), not =(oid,oid).
	input := t.ID()
	switch input {
	case sqltype.VarChar:
		input = sqltype.Text
	case sqltype.Regclass, sqltype.Regtype, sqltype.Regrole:
		input = sqltype.Oid
	case sqltype.Cidr:
		input = sqltype.Inet
	}
	if t.IsRange() {
		input = sqltype.AnyRange
	}
	if t.IsMultirange() {
		input = sqltype.AnyMultirange
	}
	if sqltype.IsRegObjectAlias(input) || sqltype.IsRoutineAlias(input) || sqltype.IsOperatorAlias(input) || sqltype.IsRegTS(input) {
		input = sqltype.Oid
	}
	if t.IsEnum() {
		input = sqltype.AnyEnum // Released polymorphic anyenum operator input.
	}
	strategy := int16(0)
	if name == "=" {
		strategy = 3
		if class.IsHash() {
			strategy = 1
		}
	}
	var member uint32
	if strategy != 0 {
		row, ok := view.FamilyOperator(fact.Family, ids.OID(input), ids.OID(input), strategy, 's')
		if ok {
			operator, exists := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: row.Operator})
			if exists && operator.Name() == name && operator.Left == ids.OID(input) && operator.Right == ids.OID(input) {
				member = uint32(row.Address().ObjectID)
			}
		}
	}
	return sqltype.BindExclusionOperator(usage, class, name, member)
}

// RangeTypeRebinder returns the range rebinder that typedef.ReownDomainTypes
// runs on an unpublished candidate, before identity relocation. It selects
// genuine live support from next and rebuilds the immutable capture with the
// destination identities of mapping and the subtype generations; no source
// comparison plan is transplanted.
func RangeTypeRebinder(ctx context.Context, next *catalog.State, mapping map[ids.ObjectAddress]ids.ObjectAddress) func(sqltype.RangeDefinition) (sqltype.RangeDefinition, error) {
	return func(definition sqltype.RangeDefinition) (sqltype.RangeDefinition, error) {
		view := catalog.NewRead(nil, next)
		class, ok := view.IndexClass(ids.OID(definition.Class.OID()))
		if !ok {
			return definition, fmt.Errorf("stuntgres: missing imported range class")
		}
		class, err := BindClassSupport(view, class)
		if err != nil {
			return definition, err
		}
		mapped := func(class ids.OID, oid uint32) uint32 {
			if to, ok := mapping[ids.ObjectAddress{ClassID: class, ObjectID: ids.OID(oid)}]; ok {
				return uint32(to.ObjectID)
			}
			return oid
		}
		capture := sqltype.NewIndexClass(
			sqltype.IndexClassDefinition{
				OID:        mapped(ids.OperatorClassCatalogID, class.OID()),
				Method:     mapped(ids.AccessMethodClassID, class.MethodOID()),
				Family:     mapped(ids.OperatorFamilyClassID, class.FamilyOID()),
				Input:      mapped(ids.TypeClassID, class.InputOID()),
				Storage:    mapped(ids.TypeClassID, class.StorageOID()),
				Name:       class.Name,
				FamilyName: class.Family,
				Hash:       class.IsHash(),
				GiST:       class.IsGiST(),
				Brin:       class.IsBrin(),
				SPGiST:     class.IsSPGiST(),
			},
		)
		support := class.Support(1)
		support.Class = mapped(ids.OperatorClassCatalogID, support.Class)
		support.Family = mapped(ids.OperatorFamilyClassID, support.Family)
		support.Member = mapped(ids.AccessMethodProcedureClassID, support.Member)
		support.Routine = mapped(ids.ProcedureClassID, support.Routine)
		support.Left = mapped(ids.TypeClassID, support.Left)
		support.Right = mapped(ids.TypeClassID, support.Right)
		capture = capture.WithSupport(1, support)
		definition.Class = capture
		definition.Ordering, err = sqltype.BindIndexOrdering(definition.Subtype, capture)
		definition.Diff = mapped(ids.ProcedureClassID, definition.Diff)
		return definition, err
	}
}
