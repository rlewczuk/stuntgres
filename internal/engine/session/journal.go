package session

import (
	"maps"
	"sync"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

type journalCatalog struct {
	Names             map[ids.NameKey]ids.ObjectAddress
	DefaultACLs       RecordOverlay[catalog.DefaultACLKey, *catalog.DefaultACLRecord]
	InitialPrivileges RecordOverlay[ids.ObjectAddress, *catalog.InitialPrivilegeRecord]
	SecurityLabels    RecordOverlay[catalog.SecurityLabelKey, *catalog.SecurityLabelRecord]
	Dependencies      []DependencyObservation
	// Immutable descriptor-edit history: one shared node per RecordDescriptor
	// write and the number of distinct descriptor addresses it covers.
	descriptorEdits    *descriptorEdit
	descriptorEditKeys int
}

type journalStorage struct {
	Generators map[ids.ObjectAddress]*storage.SequenceGenerator
	// Deferred genuine tuple debris retains its exact heap incarnation until
	// owner disposal, without invalidating this journal's own storage fences.
	DiscardedHeaps []HeapDiscard
	Indexes        IndexSlot
	Statistics     map[ids.ObjectAddress]StatisticsChange
}

type journalRoles struct {
	RolesBase    *access.RoleRecord
	Roles        *access.RoleRecord
	RetiredRoles map[authorization.PrincipalRef]struct{}
	// overlay is the journal this one differs from only by rebased roles; an
	// ordinary Clone starts an overlay of its own.
	overlay *Journal
}

type journalCache struct {
	// Engine.mu protects direct cache access. cacheMu also serializes cache
	// updates with detached Clone, without covering any slot Clone callback.
	CachedBase       *catalog.State
	Cached           catalog.Read
	CatalogIndexMemo CatalogIndexMemoSlot // Engine.Mu; core's frontier memo for the journal's private pair.
	cacheMu          *sync.Mutex
}

type journalFlags struct {
	ParameterWritten     bool
	ParameterIncarnation uint64
	Fences               []Fence // Feature commit preconditions, in recording order.
	RawDatabaseDML       bool
	Enum                 EnumSlot
	Domain               DomainSlot
	DomainChanged        bool
}

// Journal is a transaction's private catalog overlay: transactional
// descriptors, row shapes and generators. Original descriptors and name
// bindings are commit preconditions, not undo data.
//
// The transaction owner holds the journal. It is copy-on-write: a statement
// writes a Clone and installs it, and savepoint marks keep older journals.
// The root engine validates and publishes it under Engine.mu.
type Journal struct {
	Originals   map[ids.ObjectAddress]catalog.Descriptor
	Descriptors map[ids.ObjectAddress]catalog.Descriptor
	Storage     map[ids.ObjectAddress]StorageChange
	journalCatalog
	journalStorage
	journalRoles
	journalCache
	journalFlags
}

// StorageChange is a relation's private storage in the journal: one canonical
// planned heap replacement plus the session-specific snapshot and runtime
// flags.
type StorageChange struct {
	Shape       storage.RowShape
	Relation    *catalog.Relation
	Snapshot    []storage.RowVersion
	HasSnapshot bool
	Truncated   bool
	// Every actual TRUNCATE resets scan authority, independently of whether
	// Truncated can certify uninterrupted original-to-final heap lineage.
	TruncateScanReset bool
	// Latest replacement's diagnostic mode is distinct from uninterrupted
	// original-to-final concurrent provenance. A plain rewrite breaks the latter.
	MaterializedConcurrent bool
	MaterializedContinuous bool
}

// HeapDiscard owns immutable created versions lost by a private stage/root.
// Storage, not Address alone, decides whether disposal may retain the slots.
type HeapDiscard struct {
	Address  ids.ObjectAddress
	Storage  *storage.Relation
	Versions *storage.HeapPredecessor
}

// MergeFills merges the added-column fills into the change and drops the
// fills of attributes that next no longer has. It replaces, never mutates, the
// change's fill map, which earlier journals may share.
func (c *StorageChange) MergeFills(fills map[int32]sqltype.Value, next *catalog.Relation) {
	if len(fills) == 0 && len(c.Shape.Fills) == 0 {
		return
	}
	merged := maps.Clone(c.Shape.Fills)
	if merged == nil {
		merged = make(map[int32]sqltype.Value, len(fills))
	}
	maps.Copy(merged, fills)
	maps.DeleteFunc(merged, func(attribute int32, _ sqltype.Value) bool { return !next.HasAttribute(attribute) })
	c.Shape.Fills = merged
}

// NewJournal returns an empty shareable journal. Its leaf cache mutex shares
// the journal's allocation; header-only copies retain that same mutex pointer.
// A zero-value journal is only for unshared, externally serialized scratch use.
func NewJournal() *Journal {
	n := &struct {
		Journal
		cache sync.Mutex
	}{
		Journal: Journal{
			Originals:   map[ids.ObjectAddress]catalog.Descriptor{},
			Descriptors: map[ids.ObjectAddress]catalog.Descriptor{},
			Storage:     map[ids.ObjectAddress]StorageChange{},
			journalCatalog: journalCatalog{
				Names: map[ids.NameKey]ids.ObjectAddress{},
			},
			journalStorage: journalStorage{
				Generators: map[ids.ObjectAddress]*storage.SequenceGenerator{},
			},
		},
	}
	n.Journal.cacheMu = &n.cache
	return &n.Journal
}

// Clone copies c for a new statement candidate; a nil journal clones to an
// empty one. Maps and the fence slice are copied, slots are cloned, and immutable
// fence payloads and the cached private catalog State are shared.
// The source's maps and slots must be stable under their existing owner
// contract. Cache capture alone uses its leaf mutex: foreign catalog readers
// may refresh the cache under Engine.mu while this clone runs detached.
func (c *Journal) Clone() *Journal {
	n := NewJournal()
	if c == nil {
		return n
	}
	for a, d := range c.Originals {
		n.Originals[a] = d
	}
	for a, d := range c.Descriptors {
		n.Descriptors[a] = d
	}
	for a, shape := range c.Storage {
		n.Storage[a] = shape
	}
	n.journalCatalog = cloneJournalCatalog(c)
	n.journalStorage = cloneJournalStorage(c)
	n.journalRoles = cloneJournalRoles(c)
	n.journalCache = cloneJournalCache(c, n.cacheMu)
	n.journalFlags = cloneJournalFlags(c)
	return n
}

// RebaseRoles returns a copy of c whose role record is next, derived from the
// published record base. The copy keeps c's catalog overlay and its identity.
func (c *Journal) RebaseRoles(next, base *access.RoleRecord) *Journal {
	n := c.Clone()
	n.Roles, n.RolesBase = next, base
	n.overlay = c.OverlayIdentity().journal
	return n
}

// OverlayIdentity identifies a private catalog overlay for analyses that
// depend on it: a role commit of another session, which only rebases the
// journal's roles, does not change it. It is a type of its own because the
// journal pointer does change then, so comparing that is wrong. The zero value
// means no overlay.
type OverlayIdentity struct{ journal *Journal }

// OverlayIdentity returns the identity of c's catalog overlay.
func (c *Journal) OverlayIdentity() OverlayIdentity {
	if c != nil && c.overlay != nil {
		return OverlayIdentity{c.overlay}
	}
	return OverlayIdentity{c}
}

func cloneJournalCatalog(c *Journal) journalCatalog {
	cat := journalCatalog{
		Names:              make(map[ids.NameKey]ids.ObjectAddress, len(c.Names)),
		DefaultACLs:        c.DefaultACLs.clone(),
		InitialPrivileges:  c.InitialPrivileges.clone(),
		SecurityLabels:     c.SecurityLabels.clone(),
		Dependencies:       append([]DependencyObservation(nil), c.Dependencies...),
		descriptorEdits:    c.descriptorEdits,
		descriptorEditKeys: c.descriptorEditKeys,
	}
	for k, a := range c.Names {
		cat.Names[k] = a
	}
	return cat
}

func cloneJournalStorage(c *Journal) journalStorage {
	s := journalStorage{
		Generators:     make(map[ids.ObjectAddress]*storage.SequenceGenerator, len(c.Generators)),
		DiscardedHeaps: c.DiscardedHeaps[:len(c.DiscardedHeaps):len(c.DiscardedHeaps)],
	}
	for a, g := range c.Generators {
		s.Generators[a] = g
	}
	if c.Indexes != nil {
		s.Indexes = c.Indexes.Clone()
	}
	if len(c.Statistics) != 0 {
		s.Statistics = make(map[ids.ObjectAddress]StatisticsChange, len(c.Statistics))
		for a, change := range c.Statistics {
			s.Statistics[a] = change
		}
	}
	return s
}

func cloneJournalRoles(c *Journal) journalRoles {
	r := journalRoles{RolesBase: c.RolesBase, Roles: c.Roles}
	if len(c.RetiredRoles) != 0 {
		r.RetiredRoles = make(map[authorization.PrincipalRef]struct{}, len(c.RetiredRoles))
		for ref := range c.RetiredRoles {
			r.RetiredRoles[ref] = struct{}{}
		}
	}
	return r
}

func cloneJournalCache(c *Journal, cacheMu *sync.Mutex) journalCache {
	c.lockPrivateRead()
	defer c.unlockPrivateRead()
	return journalCache{
		CachedBase:       c.CachedBase,
		Cached:           c.Cached,
		CatalogIndexMemo: c.CatalogIndexMemo,
		cacheMu:          cacheMu,
	}
}

func cloneJournalFlags(c *Journal) journalFlags {
	f := journalFlags{
		ParameterWritten:     c.ParameterWritten,
		ParameterIncarnation: c.ParameterIncarnation,
		Fences:               append([]Fence(nil), c.Fences...),
		RawDatabaseDML:       c.RawDatabaseDML,
		DomainChanged:        c.DomainChanged,
	}
	if c.Enum != nil {
		f.Enum = c.Enum.Clone()
	}
	if c.Domain != nil {
		f.Domain = c.Domain.Clone()
	}
	return f
}

// The cache lock is a leaf: never acquire an owner/engine lock or invoke a
// journal slot callback while holding it. Scratch zero-value journals remain
// externally serialized; every published journal is constructed by NewJournal.
func (c *Journal) lockPrivateRead() {
	if c.cacheMu != nil {
		c.cacheMu.Lock()
	}
}

func (c *Journal) unlockPrivateRead() {
	if c.cacheMu != nil {
		c.cacheMu.Unlock()
	}
}

// LoadCatalogIndexMemo returns the journal's catalog index frontier memo.
func (c *Journal) LoadCatalogIndexMemo() CatalogIndexMemoSlot {
	c.lockPrivateRead()
	defer c.unlockPrivateRead()
	return c.CatalogIndexMemo
}

// StoreCatalogIndexMemo replaces the journal's catalog index frontier memo.
func (c *Journal) StoreCatalogIndexMemo(memo CatalogIndexMemoSlot) {
	c.lockPrivateRead()
	defer c.unlockPrivateRead()
	c.CatalogIndexMemo = memo
}

// AddFence records f after the fences already recorded.
func (c *Journal) AddFence(f Fence) {
	c.Fences = append(c.Fences, f)
}
