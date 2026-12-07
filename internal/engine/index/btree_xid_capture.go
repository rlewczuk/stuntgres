package index

import (
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// CaptureBtreeXIDIndexesLocked pairs actual published roots with this exact
// heap prefix. Current-view provenance (not ConstructionMatches) proves row
// coverage; the latter only checks compatibility of the construction recipe.
func CaptureBtreeXIDIndexesLocked(in HashCapture, leaf exec.Leaf, source *exec.Source, mark plan.RowMark) error {
	view, parent := currentIndexSource(in, leaf, source, mark)
	if parent == nil || view.CatalogOwner() == nil || view.CatalogOwner().Sepgsql != nil {
		return nil
	}
	// Surgery can revive previously omitted versions without rebuilding
	// indexes. A matching current header pointer cannot prove their coverage.
	if headers := source.Heap.Headers; headers != nil && headers.Stamp != 0 {
		return nil
	}
	if leaf.FrozenAttributes != nil && !slices.Equal(leaf.FrozenAttributes, parent.Attributes) {
		return nil
	}
	typ, ok := view.LookupType(sqltype.Xid8)
	if !ok || !typ.IsBuiltin() {
		return nil
	}
	usage := typ.Usage()
	if !slices.ContainsFunc(parent.Columns, func(column catalog.Column) bool { return column.Usage == usage }) {
		return nil
	}
	boolean, ok := view.LookupType(sqltype.Bool)
	if !ok {
		return nil
	}
	method, ok := view.AccessMethod(catalog.BtreeMethod.OID())
	if !ok || method.Native != catalog.BtreeAccessMethod || catalog.NativeHandler(method.Handler) != method.Native {
		return nil
	}
	for address, root := range in.Roots {
		idx, ok := view.Relation(address)
		if !ok {
			continue
		}
		captured, ok := captureBtreeXIDRoot(view, parent, idx, root, leaf.Ref, usage, boolean)
		if !ok {
			continue
		}
		if in.Factory != nil && len(source.Heap.BtreeXIDIndexes) == 0 {
			physical, err := in.Factory.InitializeCapturedIndexMethodLocked(view, method)
			if err != nil {
				return err
			}
			if physical != catalog.BtreeMethod {
				return ids.ErrCatalogReplaced
			}
		}
		source.Heap.BtreeXIDIndexes = append(source.Heap.BtreeXIDIndexes, captured)
	}
	return nil
}

func captureBtreeXIDRoot(view catalog.Read, parent, idx *catalog.Relation, root *storage.IndexRoot, ref ids.ObjectRef, usage sqltype.Usage, boolean *sqltype.Descriptor) (exec.CapturedBtreeXIDIndex, bool) {
	var capture exec.CapturedBtreeXIDIndex
	d := idx.SQLIndex
	if idx.RelationKind != catalog.IndexRelation || d == nil || d.Method != catalog.BtreeMethod || d.MethodIdentity() != catalog.BtreeMethod.OID() ||
		d.Parent != parent.Address() || !d.Ready || !d.Valid || !d.Live || len(d.Keys) != 1 ||
		root == nil || root.Hash != nil || root.Brin != nil || root.Bloom != nil || root.Gin != nil ||
		(d.Predicate != nil) != (root.Membership != nil) || d.Predicate == nil && root.MembershipVersions != nil {
		return capture, false
	}
	key := d.Keys[0]
	if key.Derived != nil || key.Attribute <= 0 || key.Collation != 0 || key.CollationRef != (sqltype.CollationRef{}) {
		return capture, false
	}
	slot := slices.Index(parent.Attributes, key.Attribute)
	if slot < 0 || slot >= len(parent.Columns) || parent.Columns[slot].Usage != usage || !ConstructionMatches(root, idx) {
		return capture, false
	}
	native, _ := sqltype.LookupIndexClass("xid8_ops")
	class, ok := view.OperatorClass(ids.OID(key.Class.OID()))
	input := ids.OID(sqltype.Xid8)
	if !ok || !key.Class.SameIdentity(native) || class.Method != d.MethodIdentity() ||
		class.Family != ids.OID(native.FamilyOID()) || class.InputType != input {
		return capture, false
	}
	ordering, err := routine.BindIndexOrdering(view, usage, key.Class)
	if err != nil || ordering.Support().Provider != sqltype.BuiltinIndexSupport || ordering.Support().Routine != 5096 { // xid8cmp
		return capture, false
	}
	capture = exec.CapturedBtreeXIDIndex{
		Address: idx.Address(), Name: idx.Name(), Root: root, Attribute: key.Attribute, Slot: slot,
		Usage: usage, Boolean: boolean, Ordering: ordering, Desc: key.Desc, NullsFirst: key.NullsFirst,
	}
	if !bindBtreeXIDSearchMembers(view, class, &capture) {
		return exec.CapturedBtreeXIDIndex{}, false
	}
	if predicate := d.Predicate; predicate != nil {
		if slot >= len(predicate.Attributes) || predicate.Attributes[slot] != key.Attribute {
			return exec.CapturedBtreeXIDIndex{}, false
		}
		probe, ok := plan.BtreeXIDRangeComparison(predicate.Execution, ref, 1, 1)
		if !ok || probe.Parameter != 0 {
			return exec.CapturedBtreeXIDIndex{}, false
		}
		capture.Partial, ok = capture.Bound(probe)
		if !ok {
			return exec.CapturedBtreeXIDIndex{}, false
		}
	}
	return capture, true
}

func bindBtreeXIDSearchMembers(view catalog.Read, class *catalog.OperatorClass, capture *exec.CapturedBtreeXIDIndex) bool {
	var operators [5]*catalog.Operator
	haveMember := false
	for i, name := range btreeGiSTSearchOperators[:5] {
		if i == 2 { // Equality is not a cutoff.
			continue
		}
		strategy := int16(i + 1)
		member, ok := view.FamilyOperator(class.Family, class.InputType, class.InputType, strategy, 's')
		if !ok || member.Revision() == 0 || member.Method != class.Method || member.Family != class.Family ||
			member.Left != class.InputType || member.Right != class.InputType || member.Number != strategy || member.SortFamily != 0 {
			continue
		}
		operators[i], capture.Procedures[i] = btreeGiSTSearchProcedure(view, class.InputType, member.Operator, name)
		haveMember = haveMember || operators[i] != nil
	}
	for i, op := range operators {
		peer := operators[4-i]
		capture.Commutes[i] = op != nil && peer != nil && op.Commutator == peer.Address().ObjectID && peer.Commutator == op.Address().ObjectID
	}
	return haveMember
}
