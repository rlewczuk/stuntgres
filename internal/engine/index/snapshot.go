package index

import (
	"context"
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

// Captured under the source catalog/storage mutex. Replacement owns these
// containers; roots, descriptors and scalar payloads remain immutable source data.
type Snapshot struct {
	sourceCatalog catalog.Read
	Sources       map[ids.ObjectAddress]SnapshotSource
	Mapping       map[ids.ObjectAddress]ids.ObjectAddress
	imports       map[*sqltype.Descriptor]*sqltype.Descriptor
	PartitionRows map[ids.ObjectAddress]PartitionRowHistory
}

type SnapshotSource struct {
	Index, Parent *catalog.Relation
	Store         storage.Relation
	Root          *storage.IndexRoot
	Frontier      ids.CommitSeq
}

func (snapshot *Snapshot) CaptureMapping(mapping map[ids.ObjectAddress]ids.ObjectAddress, imports map[*sqltype.Descriptor]*sqltype.Descriptor) {
	if snapshot == nil {
		return
	}
	snapshot.Mapping, snapshot.imports = maps.Clone(mapping), maps.Clone(imports)
	if len(mapping) != 0 && len(snapshot.PartitionRows) != 0 {
		histories := make(map[ids.ObjectAddress]PartitionRowHistory, len(snapshot.PartitionRows))
		for address, history := range snapshot.PartitionRows {
			histories[snapshot.Destination(address)] = history
		}
		snapshot.PartitionRows = histories
	}
}

func (snapshot *Snapshot) Destination(address ids.ObjectAddress) ids.ObjectAddress {
	if destination, ok := snapshot.Mapping[address]; ok {
		return destination
	}
	return address
}

func (snapshot *Snapshot) Datum(
	value sqltype.Value,
	target *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	aclImport func(sqltype.Value) (sqltype.Value, error),
) (sqltype.Value, error) {
	value, err := typedef.ReownDomainDatum(value, target, collation, snapshot.imports, aclImport)
	if err != nil {
		return sqltype.Value{}, err
	}
	if !value.IsNull() && target.ContainsRegclass() {
		value, err = regobj.RemapClassDatum(value, func(id ids.OID) ids.OID {
			return snapshot.Destination(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: id}).ObjectID
		})
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if !value.IsNull() && (target.ContainsRegtype() || target.ContainsRegObject()) {
		value, err = regobj.RemapAliasDatum(value, snapshot.Destination)
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if !value.IsNull() && target.ContainsRegproc() {
		value, err = regobj.RemapRoutineDatum(value, func(id ids.OID) ids.OID {
			return snapshot.Destination(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: id}).ObjectID
		})
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if !value.IsNull() && target.ContainsOperatorAlias() {
		value, err = regobj.RemapOperatorDatum(value, func(id ids.OID) ids.OID {
			return snapshot.Destination(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: id}).ObjectID
		})
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if !value.IsNull() && target.ContainsRegTS() {
		value, err = regobj.RemapTextSearchDatum(value, snapshot.Destination)
	}
	return value, err
}

// Row identities in positions are the source identities saved before remint.
// No predicate, expression or domain conversion is executed by this transport.
func (snapshot *Snapshot) Transport(
	ctx context.Context,
	view catalog.Read,
	relations map[ids.ObjectAddress]*storage.Relation,
	positions map[ids.ObjectAddress]map[RowIdentity]int,
) (map[ids.ObjectAddress]*storage.IndexRoot, error) {
	return snapshot.TransportRows(ctx, view, relations, positions, false)
}

// Same-logical-ID type generation changes retain every physical version and
// produced key. Replacement's ordinary transport still compacts live rows.
func (snapshot *Snapshot) TransportRows(
	ctx context.Context,
	view catalog.Read,
	relations map[ids.ObjectAddress]*storage.Relation,
	positions map[ids.ObjectAddress]map[RowIdentity]int,
	preserveVersions bool,
) (map[ids.ObjectAddress]*storage.IndexRoot, error) {
	next := view.State()
	roots := make(map[ids.ObjectAddress]*storage.IndexRoot, len(snapshot.Sources))
	// Per parent, record whether the destination preserves every physical row
	// position and version identity, not just the same row count.
	checkedParents := make(map[ids.ObjectAddress]bool)
	collation := typedef.RemappedCollationCapabilities(next, snapshot.Mapping)
	for sourceAddress, source := range snapshot.Sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		address := snapshot.Destination(sourceAddress)
		index, ok := next.Relation(address)
		if !ok ||
			index.SQLIndex == nil ||
			index.SQLIndex.Parent != snapshot.Destination(source.Parent.Address()) ||
			len(index.SQLIndex.Keys) != len(source.Index.SQLIndex.Keys) ||
			index.SQLIndex.Method != source.Index.SQLIndex.Method ||
			index.SQLIndex.MethodIdentity() != snapshot.Destination(
				ids.ObjectAddress{ClassID: ids.AccessMethodClassID, ObjectID: source.Index.SQLIndex.MethodIdentity()},
			).ObjectID {
			return nil, ids.ErrCatalogReplaced
		}
		parent, ok := next.Relation(index.SQLIndex.Parent)
		if !ok {
			return nil, ids.ErrCatalogReplaced
		}
		store, selected := relations[parent.Address()], positions[parent.Address()]
		if store == nil || selected == nil {
			return nil, ids.ErrCatalogReplaced
		}
		exactPositions, checked := checkedParents[parent.Address()]
		if !checked {
			count := 0
			exactPositions = preserveVersions && len(snapshot.imports) != 0
			for sourcePosition, row := range source.Store.Versions {
				row = source.Store.Headers.Apply(row)
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if !preserveVersions && !visibility.LiveVersion(row, source.Frontier, source.Store.Ends, nil) {
					continue
				}
				position, ok := selected[RowIdentity{Row: row.Row, Version: row.Version}]
				if !ok || position < 0 || position >= len(store.Versions) {
					return nil, ids.ErrCatalogReplaced
				}
				if exactPositions {
					target := store.Versions[position]
					exactPositions = position == sourcePosition && row.Row == target.Row && row.Version == target.Version
				}
				count++
			}
			if count != len(selected) || count != len(store.Versions) {
				return nil, ids.ErrCatalogReplaced
			}
			checkedParents[parent.Address()] = exactPositions
		}
		usage := make([]sqltype.Usage, len(index.SQLIndex.Keys))
		for i, key := range index.SQLIndex.Keys {
			var err error
			usage[i], err = KeyUsage(parent, key)
			if err != nil {
				return nil, err
			}
		}
		if source.Root.Brin != nil {
			root, err := snapshot.transportBrinRoot(ctx, view, source, parent, index, store, selected, collation)
			if err != nil {
				return nil, err
			}
			root.Construction = transportConstruction(source.Root, source.Index, index)
			roots[address] = root
			continue
		}
		if source.Root.Hash != nil {
			binding, err := BindHashIndex(view, parent, index.SQLIndex)
			if err != nil {
				return nil, err
			}
			hash := &storage.HashRoot{
				Buckets:    make(map[uint64][]storage.HashEntry),
				Binding:    binding,
				Storage:    store.IndexIdentity(),
				Generation: store.Generation,
				Prefix:     len(store.Versions),
				Ends:       store.Ends,
			}
			for _, bucket := range source.Root.Hash.Buckets {
				for _, entry := range bucket {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					position, ok := selected[RowIdentity{Row: entry.Row, Version: entry.Version}]
					if !ok {
						continue
					}
					entry.Key, err = snapshot.Datum(entry.Key, usage[0].Type, collation, next.ACLItemImport())
					if err != nil {
						return nil, err
					}
					row := store.Versions[position]
					entry.Row, entry.Version, entry.Position = row.Row, row.Version, position
					h, err := binding.Provider.Hash(ctx, entry.Key)
					if err != nil {
						return nil, err
					}
					hash.Buckets[h] = append(hash.Buckets[h], entry)
				}
			}
			if err := hash.CaptureRowEntries(ctx, index.SQLIndex); err != nil {
				return nil, err
			}
			roots[address] = &storage.IndexRoot{Construction: transportConstruction(source.Root, source.Index, index), Hash: hash}
		} else {
			ordering, err := bindIndexKeys(view, parent, index.SQLIndex)
			if err != nil {
				return nil, err
			}
			var ginGeneration *storage.GinRoot
			if preserveVersions && source.Root.Gin != nil && len(snapshot.imports) != 0 {
				ginGeneration, err = snapshot.transportHstoreGinGeneration(view, source, parent, index)
				if err != nil {
					return nil, err
				}
				if ginGeneration != nil && !exactPositions {
					return nil, ids.ErrCatalogReplaced
				}
			}
			// Checked plain intarray keys share their exact heap box. Once
			// the source key/slot has been proved, the destination row owns
			// the remapped array; do not recursively remint a second copy.
			var plainSlots [32]int
			var sourceSlots []int
			if len(ordering.intarrayLimits) != 0 && len(ordering.Keys) <= len(plainSlots) {
				sourceSlots = plainSlots[:len(ordering.Keys)]
				for i, key := range source.Index.SQLIndex.Keys {
					sourceSlots[i] = -1
					if ordering.intarrayLimits[i] != 0 && ordering.Slots[i] >= 0 && key.Derived == nil {
						sourceSlots[i] = slices.Index(source.Parent.Attributes, key.Attribute)
					}
				}
			}
			entries := make([]storage.IndexEntry, 0, min(len(source.Root.Entries), len(store.Versions)))
			ginMainCount := 0
			var pendingIdentities map[RowIdentity]bool
			if source.Root.Gin != nil && ginGeneration == nil && len(source.Root.Gin.Pending) != 0 {
				pendingIdentities = make(map[RowIdentity]bool)
				for _, token := range source.Root.Gin.Pending[0].Tokens {
					for _, posting := range token.Postings {
						pendingIdentities[RowIdentity{Row: posting.Row, Version: posting.Version}] = true
					}
				}
			}
			for _, entry := range source.Root.Entries {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				position, ok := selected[RowIdentity{Row: entry.Row, Version: entry.Version}]
				if !ok {
					continue
				}
				row := &store.Versions[position]
				var oldRow *storage.RowVersion
				if sourceSlots != nil && entry.Position >= 0 && entry.Position < len(source.Store.Versions) {
					previous := &source.Store.Versions[entry.Position]
					if previous.Row == entry.Row && previous.Version == entry.Version {
						oldRow = previous
					}
				}
				keys := entry.Keys
				copied := false
				for i, value := range entry.Keys {
					var rebound sqltype.Value
					if oldRow != nil && sourceSlots[i] >= 0 && sourceSlots[i] < len(oldRow.Values) &&
						oldRow.Values[sourceSlots[i]] == value && ordering.Slots[i] < len(row.Values) &&
						row.Values[ordering.Slots[i]].Type() == usage[i].Type {
						rebound = row.Values[ordering.Slots[i]]
					} else {
						rebound, err = snapshot.Datum(value, usage[i].Type, collation, next.ACLItemImport())
						if err != nil {
							return nil, err
						}
					}
					if rebound != value {
						if !copied {
							keys = slices.Clone(entry.Keys)
							copied = true
						}
						keys[i] = rebound
					}
				}
				mapped := storage.IndexEntry{Keys: keys, Row: row.Row, Version: row.Version, Position: position}
				entries = append(entries, mapped)
				if source.Root.Gin != nil && ginGeneration == nil && !pendingIdentities[RowIdentity{Row: entry.Row, Version: entry.Version}] {
					last := len(entries) - 1
					entries[ginMainCount], entries[last] = entries[last], entries[ginMainCount]
					ginMainCount++
				}
			}
			if index.SQLIndex.Method == catalog.BtreeMethod {
				if err := ordering.Sort(ctx, entries); err != nil {
					return nil, err
				}
			}
			if index.SQLIndex.Method == catalog.GistMethod && indexHasLtreeArrayGiST(view, index.SQLIndex) {
				rebuilt, err := ltreeArrayGiSTRoot(ctx, ltreeArrayGiSTRootInput{
					View:       view,
					Parent:     parent,
					Definition: index.SQLIndex,
					Entries:    entries,
					Store:      store,
					Generation: store.Generation,
					Prefix:     len(store.Versions),
					Ends:       store.Ends,
					Old:        nil,
				})
				if err != nil {
					return nil, err
				}
				rebuilt.Construction = transportConstruction(source.Root, source.Index, index)
				roots[address] = rebuilt
			} else if index.SQLIndex.Method == catalog.BloomMethod {
				rebuilt, err := bloomRoot(ctx, bloomRootInput{
					View:       view,
					Parent:     parent,
					Index:      index,
					Entries:    entries,
					Store:      store,
					Generation: store.Generation,
					Prefix:     len(store.Versions),
					Ends:       store.Ends,
					Old:        nil,
				})
				if err != nil {
					return nil, err
				}
				rebuilt.Construction = transportConstruction(source.Root, source.Index, index)
				roots[address] = rebuilt
			} else if index.SQLIndex.Method == catalog.GinMethod {
				if ginGeneration != nil {
					rebuilt := logicalIndexRoot(index.SQLIndex, entries, transportConstruction(source.Root, source.Index, index))
					rebuilt.Gin = ginGeneration
					roots[address] = rebuilt
					continue
				}
				bindings, err := BindGinIndex(view, parent, index.SQLIndex)
				if err != nil {
					return nil, err
				}
				payload, err := storage.BuildGin(ctx, bindings, entries[:ginMainCount], sqltype.InputEnvironment{})
				if err != nil {
					return nil, err
				}
				if ginMainCount != len(entries) {
					pending, err := storage.BuildGin(ctx, bindings, entries[ginMainCount:], sqltype.InputEnvironment{})
					if err != nil {
						return nil, err
					}
					payload.Pending = pending.Columns
				}
				rebuilt := logicalIndexRoot(index.SQLIndex, entries, transportConstruction(source.Root, source.Index, index))
				rebuilt.Gin = payload
				roots[address] = rebuilt
			} else {
				roots[address] = logicalIndexRoot(index.SQLIndex, entries, transportConstruction(source.Root, source.Index, index))
			}
		}
	}
	return roots, ctx.Err()
}
