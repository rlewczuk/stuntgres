package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/table"
	"sync"
)

// A source owns this bridge, never the cache. Admission captures scalar identity;
// actual Open revalidates committed incarnation under Engine.Mu before entering
// the leaf cache mutex. No preparation/catalog scan increments read usage.
type logicalBufferRead struct {
	// Engine.Mu precedes this mutex; Close takes only this mutex then the
	// cache leaf. Parallel scan invocations share one capture-owned lease.
	mu        sync.Mutex
	engine    *Engine
	key       logicalBufferKey
	owner     ids.SessionToken
	cache     *logicalBufferCache
	entry     *logicalBufferEntry
	opened    bool
	authority *exec.Authority
	// Only index captures collect. Operation supplies live restricted/proconfig
	// settings at Open; its transaction owner serializes the pending Writer.
	op  *session.Operation
	ref ids.ObjectRef
}

func (r *logicalBufferRead) Open() {
	e := r.engine
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if r.authority == nil {
		return
	}
	host, ok := r.authority.Host.(*statementHost)
	if !ok || host == nil {
		return
	}
	s := host.scope()
	if s.Op == nil || s.Op.Session == nil || s.Engine() != e || EngineOf(s.Op.Session) != e || s.Op.Session.SessionToken != r.owner || s.Active() != nil {
		return
	}
	if valid, hits, reads := r.openLocked(1); valid {
		s.stmtStats.recordStatementCounters(statistics.StatementCounters{SharedHit: hits, SharedRead: reads})
	}
}

// Engine.Mu is held. The cache returns the atomic resident-before-touch outcome;
// the capture mutex is released before invoking settings or statistics owners.
// The page is accessed several times in a row. After the first access it stays
// resident, unless the cache did not admit it.
func (r *logicalBufferRead) openLocked(accesses int64) (valid bool, hits, reads int64) {
	valid, resident := r.openCacheLocked()
	if !valid {
		return false, 0, 0
	}
	if resident {
		hits = 1
	} else {
		reads = 1
	}
	r.mu.Lock()
	cached := r.entry != nil
	for range min(accesses-1, 5) { // Usage saturates.
		r.cache.touch(r.entry)
	}
	r.mu.Unlock()
	if cached {
		hits += accesses - 1
	} else {
		reads += accesses - 1
	}
	// Cache leaf is released before settings or provider authority is entered.
	if r.op != nil && !r.op.Released {
		_, _, policy := r.op.EffectiveSettings().StatsConfiguration()
		PayloadOf(r.op.Session).statsWriter.IndexBlocks(&r.engine.Statistics, statistics.Key{Object: r.ref, Category: statistics.Relation}, policy, hits, reads)
	}
	return true, hits, reads
}

// Engine.Mu is held. This cache-only half is safe for a qualified worker: no
// operation, lexical scope, settings or cumulative Writer is touched.
func (r *logicalBufferRead) openCacheLocked() (valid, resident bool) {
	e := r.engine
	// Unpublished template runtimes have no cluster. A bridge from a retired
	// runtime cannot acquire a shared cache owner before attachment.
	if e.Cluster == nil {
		return false, false
	}
	view := e.Catalog.Current()
	database, exists := view.Database(e.Catalog.DatabaseAddress())
	if !exists || e.Cluster.Targets[database.Name()] != e || view.Epoch() != r.key.epoch {
		return false, false
	}
	relation, ok := view.Relation(r.key.relation)
	if !ok {
		return false, false
	}
	key, eligible := logicalBufferIdentity(view, relation)
	if !eligible || key != r.key.logicalBufferIncarnation {
		return false, false
	}
	r.mu.Lock()
	cache := e.logicalBuffersLocked()
	resident = false
	if r.opened && r.entry != nil {
		resident = cache.touch(r.entry)
	}
	if !resident {
		// A retired lease can only reopen with the live descriptor's permanence.
		r.entry, resident = cache.open(r.key, r.owner, permanentLogicalBuffer(view, relation, r.key.fork))
	}
	r.opened, r.cache = true, cache
	r.mu.Unlock()
	return true, resident
}
func (r *logicalBufferRead) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cache != nil {
		r.cache.close(r.entry, r.owner)
	}
	r.cache, r.entry, r.opened = nil, nil, false
}

// Caller holds Engine.Mu and has validated a registered cluster owner.
func (e *Engine) logicalBuffersLocked() *logicalBufferCache {
	if e.Cluster.buffercache == nil {
		definition, _ := e.Settings.Lookup("shared_buffers")
		e.Cluster.buffercache = &logicalBufferCache{capacity: int64(definition.DefaultValue().Number)}
	}
	return e.Cluster.buffercache
}

const logicalInitFork = 3

func permanentLogicalBuffer(view catalog.Read, relation *catalog.Relation, fork int16) bool {
	return fork == logicalInitFork || logicalBufferPersistence(view, relation) == "logged"
}

func logicalBufferPersistence(view catalog.Read, relation *catalog.Relation) string {
	if relation != nil && relation.SQLIndex != nil {
		relation, _ = view.Relation(relation.SQLIndex.Parent)
	}
	if relation == nil {
		return ""
	}
	return table.EffectivePersistence(view, relation)
}

func logicalBufferIdentity(view catalog.Read, relation *catalog.Relation) (logicalBufferIncarnation, bool) {
	if relation == nil || view.CatalogOwner() == nil {
		return logicalBufferIncarnation{}, false
	}
	namespace, ok := view.Namespace(relation.Namespace())
	if !ok || namespace.Temporary != (ids.SessionToken{}) {
		return logicalBufferIncarnation{}, false
	}
	node := relation.EffectiveStorageLocator(view)
	if node == 0 {
		return logicalBufferIncarnation{}, false
	}
	key := logicalBufferIncarnation{
		domain:   view.CatalogOwner().Domain,
		epoch:    view.Epoch(),
		relation: relation.Address(),
		node:     node,
		space:    catalog.DefaultTablespaceOID,
		database: view.CatalogOwner().DatabaseAddress().ObjectID,
	}
	if catalog.SharedRelation(relation) {
		key.space, key.database = catalog.GlobalTablespaceOID, 0
	}
	return key, true
}
func (e *Engine) logicalBufferReadKeyLocked(scope *StatementScope, view catalog.Read, address ids.ObjectAddress) (logicalBufferKey, *catalog.Relation) {
	// CREATE DATABASE's private replacement target is not an execution/cache
	// owner until the database is published and attached to its real cluster.
	if e.Cluster == nil {
		return logicalBufferKey{}, nil
	}
	relation, ok := view.Relation(address)
	if !ok {
		return logicalBufferKey{}, nil
	}
	// Private heap rewrites retain committed locators until publication. An
	// attached index shares its parent's rewrite intent, not its journal key.
	owner := address
	if relation.SQLIndex != nil {
		owner = relation.SQLIndex.Parent
	}
	if journal := scope.PendingCatalog(); journal != nil && journal.Storage[owner].Shape.Rewritten {
		return logicalBufferKey{}, nil
	}
	key, eligible := logicalBufferIdentity(view, relation)
	if !eligible {
		return logicalBufferKey{}, nil
	}
	current := e.Catalog.Current()
	committed, ok := current.Relation(address)
	if !ok {
		return logicalBufferKey{}, nil
	}
	incumbent, eligible := logicalBufferIdentity(current, committed)
	if !eligible || incumbent != key {
		return logicalBufferKey{}, nil
	}
	// A private persistence change can expose a new fork at the same
	// locator. Do not admit it as part of the committed incarnation.
	if current.State() != view.State() && logicalBufferPersistence(current, committed) != logicalBufferPersistence(view, relation) {
		return logicalBufferKey{}, nil
	}
	return logicalBufferKey{logicalBufferIncarnation: key}, committed
}

// Caller holds Engine.Mu.
func (e *Engine) reconcileLogicalBuffersLocked() {
	e.reconcileLogicalBuffersSinceLocked(nil)
}

// Reconcile sparse occupancy only. Publication supplies the immediate
// predecessor to catch persistence changes that keep the same locator, even
// on the init fork where the buffer's permanent bit itself would not change.
// Rename/owner/ACL do not retire a storage incarnation. Caller holds Engine.Mu;
// point lookups below invoke neither providers nor callbacks under the leaf lock.
func (e *Engine) reconcileLogicalBuffersSinceLocked(predecessor *catalog.State) {
	// The template-copy lifecycle deliberately publishes a private catalog
	// before assigning Cluster. There is no shared cache to invalidate there.
	if e.Cluster == nil {
		return
	}
	cache := e.Cluster.buffercache
	if cache == nil {
		return
	}
	view := e.Catalog.Current()
	previous := e.Catalog.Read(predecessor)
	checkPersistence := predecessor != nil && predecessor != view.State()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for key, entry := range cache.byKey {
		if key.database != 0 {
			if _, live := view.Database(ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: key.database}); !live {
				cache.retireLocked(key, entry)
				continue
			}
		}
		if key.domain != view.CatalogOwner().Domain {
			continue
		}
		relation, _ := view.Relation(key.relation)
		current, eligible := logicalBufferIdentity(view, relation)
		if !eligible || current != key.logicalBufferIncarnation {
			cache.retireLocked(key, entry)
			continue
		}
		if checkPersistence {
			prior, _ := previous.Relation(key.relation)
			if logicalBufferPersistence(previous, prior) != logicalBufferPersistence(view, relation) {
				cache.retireLocked(key, entry)
			}
		}
	}
}
