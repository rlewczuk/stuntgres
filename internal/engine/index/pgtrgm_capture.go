package index

import (
	"cmp"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// TrigramIndexCapture checks root provenance and class authority without
// reading data or running support procedures. EXPLAIN uses the same proof.
func TrigramIndexCapture(read catalog.Read, parent, idx *catalog.Relation, root *storage.IndexRoot) (exec.CapturedTrigramIndex, bool) {
	var capture exec.CapturedTrigramIndex
	if owner := read.CatalogOwner(); owner == nil || owner.Sepgsql != nil {
		return capture, false
	}
	if parent == nil || parent.RelationKind != catalog.TableRelation || parent.Partition != nil || parent.Membership != nil ||
		parent.Security.RLSEnabled || catalog.InheritanceParticipant(read, parent) ||
		idx == nil || idx.SQLIndex == nil || root == nil {
		return capture, false
	}
	d := idx.SQLIndex
	if d.Parent != parent.Address() || d.PartitionParent != (ids.ObjectAddress{}) || d.Predicate != nil || !d.Ready || !d.Valid || !d.Live ||
		(d.Method != catalog.GinMethod && d.Method != catalog.GistMethod) || d.MethodIdentity() != d.Method.OID() || !ConstructionMatches(root, idx) {
		return capture, false
	}
	method, ok := read.AccessMethod(d.MethodIdentity())
	if !ok || (catalog.AccessMethodProvider{}).Validate(read, method) != nil {
		return capture, false
	}
	physical, ok := method.IndexImplementation()
	if !ok || physical != d.Method {
		return capture, false
	}
	if d.Method == catalog.GinMethod && (root.Gin == nil || len(root.Gin.Columns) != len(d.Keys) ||
		len(root.Gin.Pending) != 0 && len(root.Gin.Pending) != len(d.Keys)) {
		return capture, false
	}
	for _, key := range d.Keys {
		if key.Derived != nil || key.Attribute <= 0 {
			return capture, false
		}
	}
	for i, key := range d.Keys {
		class, ok := read.OperatorClass(ids.OID(key.Class.OID()))
		if !ok || class.Origin == nil || class.Method != d.MethodIdentity() || uint32(class.Family) != key.Class.FamilyOID() {
			continue
		}
		slot := slices.Index(parent.Attributes, key.Attribute)
		if slot < 0 || slot >= len(parent.Columns) {
			continue
		}
		usage := KeyCollation(parent.Columns[slot].Usage, key)
		if usage.Type == nil || usage.Type.ID() != sqltype.Text || !usage.Collation.Valid() || usage.Collation.Unicode() {
			continue
		}
		bindings, err := extension.PgTrgmClassBindings(read, class)
		if err != nil {
			continue
		}
		if d.Method == catalog.GinMethod {
			bound, err := routine.BindClassSupport(read, key.Class)
			if err != nil || !bound.IsTrigramGin() {
				continue
			}
			binding := root.Gin.Columns[i].Binding
			if binding.Class != bound || binding.Usage != usage ||
				len(root.Gin.Pending) != 0 && !root.Gin.Pending[i].Binding.Same(binding) {
				continue
			}
		}
		capture.Keys = append(capture.Keys, exec.CapturedTrigramKey{Ordinal: i, Slot: slot, Attribute: key.Attribute, Usage: usage, Bindings: bindings})
	}
	if len(capture.Keys) == 0 {
		return exec.CapturedTrigramIndex{}, false
	}
	capture.Address, capture.Name, capture.Method, capture.Root = idx.Address(), idx.Name(), d.Method, root
	return capture, true
}

// CaptureTrigramIndexesLocked borrows the current published index roots only
// when the simultaneously admitted heap generation, prefix and end root are
// that same committed state. The executor does not re-open today's index.
func CaptureTrigramIndexesLocked(in HashCapture, leaf exec.Leaf, source *exec.Source, mark plan.RowMark) {
	if !in.Eligible || mark.Mode != 0 || source == nil || source.View == nil || source.Inheritance.Segments != nil || len(source.Heap.Own) != 0 || source.Heap.NeedsBirthFilter {
		return
	}
	data := source.View.Data()
	if data.Catalog.State() != in.Live {
		return
	}
	address := leaf.Ref.Address
	store := data.GenerationAt(address)
	if store == nil || store != in.Relations[address] || data.FrontierAt(address) != in.Commit || data.Deleted[address] != nil ||
		len(data.RewrittenFrontiers) != 0 || len(source.Heap.Committed) != len(store.Versions) || data.Ends[address] != store.Ends ||
		len(source.Heap.Committed) != 0 && &source.Heap.Committed[0] != &store.Versions[0] {
		return
	}
	parent, ok := data.Catalog.Relation(address)
	if !ok || parent != leaf.Relation {
		return
	}
	for indexAddress, root := range in.Roots {
		idx, ok := data.Catalog.Relation(indexAddress)
		if !ok || idx.SQLIndex == nil || idx.SQLIndex.Parent != address {
			continue
		}
		if capture, ok := TrigramIndexCapture(data.Catalog, parent, idx, root); ok {
			source.TrigramIndexes = append(source.TrigramIndexes, capture)
		}
	}
	slices.SortFunc(source.TrigramIndexes, func(a, b exec.CapturedTrigramIndex) int {
		return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID)
	})
}
