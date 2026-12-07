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
func CaptureBtreeXIDIndexesLocked(in HashCapture, leaf exec.Leaf, source *exec.Source, mark plan.RowMark, allowNonleading bool) error {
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
		captured := captureBtreeXIDRoot(source.Heap.BtreeXIDIndexes, view, parent, idx, root, leaf.Ref, usage, boolean, allowNonleading)
		if len(captured) == len(source.Heap.BtreeXIDIndexes) {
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
		source.Heap.BtreeXIDIndexes = captured
	}
	return nil
}

func captureBtreeXIDRoot(captures []exec.CapturedBtreeXIDIndex, view catalog.Read, parent, idx *catalog.Relation, root *storage.IndexRoot, ref ids.ObjectRef, usage sqltype.Usage, boolean *sqltype.Descriptor, allowNonleading bool) []exec.CapturedBtreeXIDIndex {
	d := idx.SQLIndex
	if idx.RelationKind != catalog.IndexRelation || d == nil || d.Method != catalog.BtreeMethod || d.MethodIdentity() != catalog.BtreeMethod.OID() ||
		d.Parent != parent.Address() || !d.Ready || !d.Valid || !d.Live ||
		root == nil || root.Hash != nil || root.Brin != nil || root.Bloom != nil || root.Gin != nil ||
		(d.Predicate != nil) != (root.Membership != nil) || d.Predicate == nil && root.MembershipVersions != nil {
		return captures
	}
	first := 0
	if len(d.Keys) > 1 {
		if !allowNonleading {
			// A disabled suffix path must not defer the ordinary heap read.
			return captures
		}
		first = 1 // Only the suffix path applies to composite roots.
	}
	native, _ := sqltype.LookupIndexClass("xid8_ops")
	input := ids.OID(sqltype.Xid8)
	var partial plan.BtreeXIDComparison
	checked := false
	for position := first; position < len(d.Keys); position++ {
		key := &d.Keys[position]
		if key.Derived != nil || key.Attribute <= 0 || key.Collation != 0 || key.CollationRef != (sqltype.CollationRef{}) {
			continue
		}
		slot := slices.Index(parent.Attributes, key.Attribute)
		if slot < 0 || slot >= len(parent.Columns) || parent.Columns[slot].Usage != usage ||
			slices.ContainsFunc(d.Keys[:position], func(prior catalog.IndexKey) bool {
				return prior.Derived == nil && prior.Attribute == key.Attribute
			}) {
			continue
		}
		if !checked {
			if !ConstructionMatches(root, idx) {
				return captures
			}
			if d.Predicate != nil {
				var ok bool
				partial, ok = plan.BtreeXIDRangeComparison(d.Predicate.Execution, ref, 1, 1)
				if !ok || partial.Parameter != 0 {
					return captures
				}
			}
			checked = true
		}
		class, ok := view.OperatorClass(ids.OID(key.Class.OID()))
		if !ok || !key.Class.SameIdentity(native) || class.Method != d.MethodIdentity() ||
			class.Family != ids.OID(native.FamilyOID()) || class.InputType != input {
			continue
		}
		ordering, err := routine.BindIndexOrdering(view, usage, key.Class)
		if err != nil || ordering.Support().Provider != sqltype.BuiltinIndexSupport || ordering.Support().Routine != 5096 { // xid8cmp
			continue
		}
		capture := exec.CapturedBtreeXIDIndex{
			Address: idx.Address(), Name: idx.Name(), Root: root, Attribute: key.Attribute, Slot: slot,
			KeyPosition: position, KeyCount: len(d.Keys),
			Usage: usage, Boolean: boolean, Ordering: ordering, Desc: key.Desc, NullsFirst: key.NullsFirst,
		}
		if !bindBtreeXIDSearchMembers(view, class, &capture) {
			continue
		}
		if predicate := d.Predicate; predicate != nil {
			if slot >= len(predicate.Attributes) || predicate.Attributes[slot] != key.Attribute {
				continue
			}
			capture.Partial, ok = capture.Bound(partial)
			if !ok {
				continue
			}
		}
		captures = append(captures, capture)
	}
	return captures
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
