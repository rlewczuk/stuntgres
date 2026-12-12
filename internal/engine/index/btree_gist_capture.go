package index

import (
	"cmp"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// BtreeGiSTRootCapture authenticates the catalog and construction recipe only.
// The producer proves that this immutable root covers the actual visible rows.
func BtreeGiSTRootCapture(view catalog.Read, parent, idx *catalog.Relation, root *storage.IndexRoot) (exec.CapturedBtreeGiSTIndex, *catalog.AccessMethod, bool) {
	var capture exec.CapturedBtreeGiSTIndex
	if idx == nil || idx.RelationKind != catalog.IndexRelation || idx.SQLIndex == nil ||
		root == nil || root.Hash != nil || root.Brin != nil || root.Bloom != nil || root.Gin != nil ||
		root.Membership != nil || root.MembershipVersions != nil || view.CatalogOwner() == nil || view.CatalogOwner().Sepgsql != nil {
		return capture, nil, false
	}
	d := idx.SQLIndex
	if d.Method != catalog.GistMethod || d.MethodIdentity() != catalog.GistMethod.OID() || d.Parent != parent.Address() ||
		d.Predicate != nil || !d.Ready || !d.Valid || !d.Live || !ConstructionMatches(root, idx) {
		return capture, nil, false
	}
	method, ok := view.AccessMethod(d.MethodIdentity())
	if !ok || method.Native != catalog.GistAccessMethod || catalog.NativeHandler(method.Handler) != method.Native {
		return capture, nil, false
	}
	for _, key := range d.Keys {
		if key.Derived != nil {
			return capture, nil, false
		}
	}
	for ordinal, key := range d.Keys {
		class, ok := view.OperatorClass(ids.OID(key.Class.OID()))
		if !ok || class.Method != d.MethodIdentity() || key.Class.MethodOID() != uint32(class.Method) || !key.Class.IsGiST() || key.Attribute <= 0 {
			continue
		}
		slot := slices.Index(parent.Attributes, key.Attribute)
		if slot < 0 || slot >= len(parent.Columns) {
			continue
		}
		usage := KeyCollation(parent.Columns[slot].Usage, key)
		if usage.Collation != (sqltype.CollationRef{}) && !usage.Collation.Valid() {
			continue
		}
		bindings, err := extension.BtreeGiSTClassBindings(view, class)
		if err != nil {
			continue
		}
		var owned *sqltype.Descriptor
		if class.InputType == ids.OID(sqltype.AnyEnum) {
			if usage.Type == nil || !usage.Type.IsEnum() || usage.Type.IsDomain() {
				continue
			}
			owned = usage.Type
		} else {
			var ok bool
			owned, ok = view.LookupType(sqltype.ID(bindings.SearchInput))
			if !ok || !owned.IsBuiltin() {
				continue
			}
			if usage.Type != owned &&
				!(class.InputType == ids.OID(sqltype.Text) && usage.Type.ID() == sqltype.VarChar && usage.Type.IsBuiltin()) &&
				!((class.InputType == ids.OID(sqltype.Cidr) || class.InputType == ids.OID(sqltype.Inet)) && usage.Type.ID() == sqltype.Cidr && usage.Type.IsBuiltin()) {
				continue
			}
		}
		search := exec.BtreeGiSTSearchKey{Attribute: key.Attribute, Slot: slot, Ordinal: ordinal, Usage: usage, CompareType: owned}
		if bindBtreeGiSTSearchProcedures(view, bindings.SearchInput, bindings.Search, &search) {
			capture.Keys = append(capture.Keys, search)
		}
	}
	if len(capture.Keys) == 0 {
		return capture, nil, false
	}
	capture.Address, capture.Name, capture.Root = idx.Address(), idx.Name(), root
	return capture, method, true
}

var btreeGiSTSearchOperators = [...]string{"<", "<=", "=", ">=", ">", "<>"}

func bindBtreeGiSTSearchProcedures(view catalog.Read, input ids.OID, operators [6]ids.OID, key *exec.BtreeGiSTSearchKey) bool {
	var members [6]*catalog.Operator
	var haveMember bool
	for i, oid := range operators {
		if oid == 0 {
			continue
		}
		members[i], key.Procedures[i] = btreeGiSTSearchProcedure(view, input, oid, btreeGiSTSearchOperators[i])
		haveMember = haveMember || members[i] != nil
	}
	for i, member := range members {
		if member == nil || member.Commutator == 0 {
			continue
		}
		commuted := i
		if i < 5 {
			commuted = 4 - i
		}
		peer, procedure := members[commuted], key.Procedures[commuted]
		if peer == nil {
			// The original SQL operator need not be in the family. Its
			// commuted member must be, and both seeded links must agree.
			peer, procedure = btreeGiSTSearchProcedure(view, input, member.Commutator, btreeGiSTSearchOperators[commuted])
		}
		if peer != nil && member.Commutator == peer.Address().ObjectID && peer.Commutator == member.Address().ObjectID {
			key.CommutedProcedures[commuted] = procedure
		}
	}
	return haveMember
}

func btreeGiSTSearchProcedure(view catalog.Read, input, oid ids.OID, name string) (*catalog.Operator, *catalog.Procedure) {
	op, ok := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: oid})
	if !ok || !routine.OperatorSeeded(op) || op.Name() != name || op.Left != input || op.Right != input || op.Result != ids.OID(sqltype.Bool) {
		return nil, nil
	}
	p, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: op.Function})
	if !ok || p.Builtin == nil || p.Builtin != routine.OperatorRoutine(name, input, input) ||
		p.Builtin.Providers&functions.OperatorRoutineProvider == 0 || !p.Strict || p.Volatility != expr.Immutable || p.DeclarationBody != nil || !routine.FmgrBuiltin(p) {
		return nil, nil
	}
	return op, p
}

// currentIndexSource proves that a source borrows the same committed heap
// publication as the live root inventory. The caller holds Engine.mu.
func currentIndexSource(in HashCapture, leaf exec.Leaf, source *exec.Source, mark plan.RowMark) (catalog.Read, *catalog.Relation) {
	if !in.Eligible || mark.Mode != 0 || source == nil || source.View == nil || source.Ref != leaf.Ref ||
		source.Inheritance.Segments != nil || source.Heap.NeedsBirthFilter || len(source.Heap.Own) != 0 ||
		len(source.Heap.Repaired) != 0 || source.RowSecurity.Program != nil || source.RowSecurity.Denied || leaf.Relation.Partition != nil ||
		leaf.Relation.Membership != nil || leaf.Relation.Inheritance != nil {
		return catalog.Read{}, nil
	}
	data := source.View.Data()
	address, view := leaf.Ref.Address, data.Catalog
	parent, ok := view.Relation(address)
	if view.State() != in.Live || view.Domain() != leaf.Ref.Domain() || view.Epoch() != leaf.Ref.Epoch ||
		!ok || parent != leaf.Relation || parent.RelationKind != catalog.TableRelation ||
		parent.Security.RLSEnabled || catalog.InheritanceHasChildren(view, address) {
		return catalog.Read{}, nil
	}
	store := data.GenerationAt(address)
	if store == nil || store != in.Relations[address] || data.FrontierAt(address) != in.Commit || data.Deleted[address] != nil ||
		len(source.Heap.Committed) != len(store.Versions) || data.Ends[address] != store.Ends || source.Heap.Headers != store.Headers {
		return catalog.Read{}, nil
	}
	if len(source.Heap.Committed) != 0 && &source.Heap.Committed[0] != &store.Versions[0] {
		return catalog.Read{}, nil
	}
	return view, parent
}

// CaptureBtreeGiSTIndexesLocked uses the same committed publication window as
// hash and bloom. No row, probe, or index entry is evaluated under Engine.mu.
func CaptureBtreeGiSTIndexesLocked(in HashCapture, leaf exec.Leaf, source *exec.Source, mark plan.RowMark) error {
	view, parent := currentIndexSource(in, leaf, source, mark)
	if parent == nil {
		return nil
	}
	for indexAddress, root := range in.Roots {
		idx, ok := view.Relation(indexAddress)
		if !ok {
			continue
		}
		capture, method, ok := BtreeGiSTRootCapture(view, parent, idx, root)
		if !ok {
			continue
		}
		if in.Factory != nil {
			physical, err := in.Factory.InitializeCapturedIndexMethodLocked(view, method)
			if err != nil {
				return err
			}
			if physical != catalog.GistMethod {
				return ids.ErrCatalogReplaced
			}
		}
		source.BtreeGiSTIndexes = append(source.BtreeGiSTIndexes, capture)
	}
	slices.SortFunc(source.BtreeGiSTIndexes, func(a, b exec.CapturedBtreeGiSTIndex) int {
		return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID)
	})
	return nil
}
