package index

import (
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

// TableIndexRoots returns the roots of the indexes that view has on table, so
// that the captures of one source walk the roots of the database once.
func TableIndexRoots(view catalog.Read, roots map[ids.ObjectAddress]*storage.IndexRoot, table ids.ObjectAddress) map[ids.ObjectAddress]*storage.IndexRoot {
	var own map[ids.ObjectAddress]*storage.IndexRoot
	for address, root := range roots {
		if idx, ok := view.Relation(address); ok && idx.SQLIndex != nil && idx.SQLIndex.Parent == table {
			if own == nil {
				own = make(map[ids.ObjectAddress]*storage.IndexRoot)
			}
			own[address] = root
		}
	}
	return own
}

// CaptureBtreeLookupLocked returns the B-tree indexes that a lookup in the
// rows of leaf in dataView may use. The view may also hold rows of its own
// transaction, which no published root covers. The caller holds Engine.mu.
func CaptureBtreeLookupLocked(in HashCapture, leaf exec.Leaf, dataView *visibility.View, metadata *storage.RelationMetadata) exec.BtreeLookupCapture {
	if len(in.Roots) == 0 || dataView == nil {
		return exec.BtreeLookupCapture{}
	}
	data, address := dataView.Data(), leaf.Ref.Address
	store, headers := data.GenerationAt(address), data.Headers[address]
	if data.NeedsBirthFilterAt(address) || headers != nil && (len(headers.Additional) != 0 || headers.Stamp != 0) ||
		store == nil || store != in.Relations[address] || !storage.SameVersionRoot(data.Committed[address], store.Versions) ||
		data.Ends[address] != store.Ends || store.Headers != nil && store.Headers.Stamp != 0 {
		return exec.BtreeLookupCapture{}
	}
	if leaf.FrozenAttributes != nil && !slices.Equal(leaf.FrozenAttributes, leaf.Relation.Attributes) {
		return exec.BtreeLookupCapture{}
	}
	return BtreeLookupCaptureOf(data.Catalog, in.Live, leaf.Relation, in.Roots, metadata)
}

// BtreeLookupCaptureOf describes the usable ones among roots, which belong to
// table, for a lookup or for EXPLAIN.
func BtreeLookupCaptureOf(view catalog.Read, live *catalog.State, table *catalog.Relation, roots map[ids.ObjectAddress]*storage.IndexRoot, metadata *storage.RelationMetadata) exec.BtreeLookupCapture {
	indexes := btreeLookupIndexes(view, live, table, roots)
	if len(indexes) == 0 {
		return exec.BtreeLookupCapture{}
	}
	capture := exec.BtreeLookupCapture{Relation: table, Indexes: indexes, Same: analyze.SameIndexExpression}
	if metadata != nil {
		capture.Statistics = metadata.Statistics
	}
	return capture
}

// btreeLookupIndexes selects the B-tree indexes that view and the
// published catalog describe alike.
func btreeLookupIndexes(view catalog.Read, live *catalog.State, table *catalog.Relation, roots map[ids.ObjectAddress]*storage.IndexRoot) []exec.CapturedBtreeLookupIndex {
	address := table.Address()
	if len(roots) == 0 || table.RelationKind != catalog.TableRelation || table.Partition != nil || table.Membership != nil || table.Inheritance != nil ||
		table.Security.RLSEnabled || view.CatalogOwner() == nil || view.CatalogOwner().Sepgsql != nil || catalog.InheritanceHasChildren(view, address) {
		return nil
	}
	if seen, ok := view.Relation(address); !ok || seen != table {
		return nil
	}
	if published, ok := live.Relation(address); !ok || published != table {
		return nil
	}
	method, ok := view.AccessMethod(catalog.BtreeMethod.OID())
	if !ok || method.Native != catalog.BtreeAccessMethod || catalog.NativeHandler(method.Handler) != method.Native {
		return nil
	}
	var indexes []exec.CapturedBtreeLookupIndex
	for indexAddress, root := range roots {
		idx, ok := view.Relation(indexAddress)
		if !ok || idx.RelationKind != catalog.IndexRelation || idx.SQLIndex == nil || idx.SQLIndex.Parent != address {
			continue
		}
		d := idx.SQLIndex
		if d.Method != catalog.BtreeMethod || d.MethodIdentity() != catalog.BtreeMethod.OID() || !d.Ready || !d.Valid || !d.Live ||
			len(d.Keys) == 0 || !callsBuiltinsOnly(view, d) {
			continue
		}
		if root == nil || root.Hash != nil || root.Brin != nil || root.Bloom != nil || root.Gin != nil ||
			(d.Predicate != nil) != (root.Membership != nil) || d.Predicate == nil && root.MembershipVersions != nil || !ConstructionMatches(root, idx) {
			continue
		}
		if published, ok := live.Relation(indexAddress); !ok || published != idx {
			continue
		}
		indexes = append(indexes, exec.CapturedBtreeLookupIndex{Relation: idx, Root: root})
	}
	return indexes
}

// callsBuiltinsOnly reports whether the expressions of d depend on nothing but
// the table, types without a domain, collations and builtin functions. Others
// may call what has changed or reads data, whatever their volatility says: then
// the index and a full scan could disagree. A domain, also one without a
// constraint, can get a CHECK that rejects what the index holds.
func callsBuiltinsOnly(view catalog.Read, d *catalog.IndexDefinition) bool {
	const firstUserOID = 16384
	other := func(ref ids.ObjectRef) bool {
		switch ref.Address.ClassID {
		case ids.RelationClassID, ids.CollationClassID:
			return false
		case ids.TypeClassID:
			t, ok := view.Type(ref.Address)
			return !ok || containsDomain(t.SQLType)
		case ids.ProcedureClassID:
			return ref.Address.ObjectID >= firstUserOID
		}
		return true
	}
	for i := range d.Keys {
		if key := d.Keys[i].Derived; key != nil && slices.ContainsFunc(key.Dependencies, other) {
			return false
		}
	}
	return d.Predicate == nil || !slices.ContainsFunc(d.Predicate.Dependencies, other)
}

// containsDomain reports whether a value of t is or can hold one of a domain.
func containsDomain(t *sqltype.Descriptor) bool {
	switch {
	case t.IsBuiltin():
		return false
	case t.IsDomain():
		return true
	case t.IsArray():
		return containsDomain(t.Element())
	case t.IsRange() || t.IsMultirange():
		definition, ok := t.RangeType().RangeDefinition()
		return !ok || containsDomain(definition.Subtype.Type)
	case t.IsComposite():
		for i := range t.CompositeLen() {
			if containsDomain(t.CompositeMember(i).Usage.Type) {
				return true
			}
		}
	}
	return false
}
