package core

import (
	"context"
	"fmt"
	"sync"
	"time"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
)

// replicationOriginState holds replication-origin coordination, guarded by
// DatabaseCluster.Mu, the shared Engine.Mu.
type replicationOriginState struct {
	// Transient exclusion only; live registrations belong to the catalog.
	reservations       map[ids.OID]replicationOriginReservation
	progress           map[ids.OID]uint64
	owners             map[ids.OID]*replicationOriginSession
	progressGeneration map[ids.ObjectAddress]uint64
}

// clusterAdmission holds reservation states/counts, guarded by Mu. Metadata
// admission takes DatabaseCluster.Mu first; terminal cleanup takes only this Mu,
// without DatabaseCluster.Mu or sess.mu.
type clusterAdmission struct {
	Mu         sync.Mutex
	entries    map[*Engine]int
	head, tail *DatabaseAdmission // Intrusive owning cohort, in admission order.
	// Both dimensions derive from the same single-use admission owner; neither
	// session publication nor SET ROLE adds a second physical reservation.
	principals map[authorization.PrincipalRef]int
}

// statsResetTimes holds immutable initialization events and cluster-Mu-guarded
// reset authorities.
type statsResetTimes struct {
	// Real initialization events in PostgreSQL timestamp microseconds, immutable
	// after construction and never replaced with catalogs.
	StartedAt      int64
	ConfigLoadedAt int64
	// Cluster reset authorities, guarded by DatabaseCluster.Mu. Database providers mirror these
	// instants; local catalog replacement is not a shared reset.
	ArchiverResetAt     time.Time
	BGWriterResetAt     time.Time
	CheckpointerResetAt time.Time
	WALResetAt          time.Time
}

// templateSeed retains a private cluster-lifetime bootstrap copy source, never
// a registered target. rolecmds initializes it once without DatabaseCluster.Mu.
type templateSeed struct {
	Once   sync.Once
	Engine *Engine
	Err    error
}

// clusterProgressViews tracks active commands across every target; membership is
// guarded by DatabaseCluster.Mu, the shared Engine.Mu.
type clusterProgressViews struct {
	copying   map[ids.SessionID]*copyProgress
	indexing  map[ids.SessionID]*indexProgress
	analyzing map[ids.SessionID]*AnalyzeProgress
}

// exportedSnapshots tracks exported cuts and a cluster-lifetime serial under DatabaseCluster.Mu, the shared Engine.Mu.
type exportedSnapshots struct {
	serial uint64
	byName map[string]*exportedSnapshot
}

// clusterAuthority holds the cluster's shared role authority and lock domain.
type clusterAuthority struct {
	Roles      access.RoleStore
	Locks      *lock.Manager
	RoleDomain ids.Domain
}

// clusterTemplate holds the cluster's template seed and target registry.
type clusterTemplate struct {
	// DefaultTarget owns shared runtime state even after its database is dropped.
	// It is selectable only while registered in Targets.
	DefaultTarget    *Engine
	NextOID          ids.OID
	TemplateSeed     templateSeed
	TemplateZeroSeed templateSeed
	templateCopies   map[*Engine]*databaseTemplateReaders
}

// clusterServices holds the cluster's shared services and logical state.
type clusterServices struct {
	// Sparse logical read-cache state; lazily initialized under Mu. Its mutex
	// is a leaf and it never retains engines, catalog roots or source owners.
	buffercache *logicalBufferCache
	// Detached image and one weakly scheduled worker; Mu owns publication.
	autoprewarm *autoprewarmState
	Admission   clusterAdmission
	// Immutable queue head root; all runtimes use this cluster's mu.
	notificationHead *session.NotificationQueuePosition
	progress         clusterProgressViews
	// Logical WAL capability, stream positions and the slot registry.
	logical logicalCluster
	// Exported cuts share this cluster mutex with all runtime publication.
	exported exportedSnapshots
}

// DatabaseCluster is owned by the pointer-stable mutex shared by its runtimes.
// targets is immutable after each publication; runtimes retain independent
// storage, object domains, visibility and session registries.
type DatabaseCluster struct {
	Mu     sync.Mutex
	Resets statsResetTimes
	// StatementStatistics survives database catalog replacement and session end.
	// Its private mutex is a leaf beneath every runtime/authority lock.
	StatementStatistics *statistics.Statements
	Targets             map[string]*Engine
	origins             replicationOriginState
	clusterAuthority
	clusterTemplate
	clusterServices
}

// Catalogs yields shared-authority holders: registered runtimes and the distinct
// retained default tombstone. It does not confer public database selection.
func (cluster *DatabaseCluster) Catalogs(yield func(*catalog.Store) bool) {
	if cluster == nil {
		return
	}
	for _, runtime := range cluster.Targets {
		if !yield(&runtime.Catalog) {
			return
		}
	}
	if cluster.DefaultTarget != nil && cluster.Targets[cluster.DefaultTarget.DatabaseName] != cluster.DefaultTarget {
		yield(&cluster.DefaultTarget.Catalog)
	}
}

// selectDatabaseLocked resolves only the selection mode, under cluster metadata.
// An empty opaque host key may own the original attachment, but an explicit
// empty database name never selects it. Default selection retains its identity.
func (cluster *DatabaseCluster) selectDatabaseLocked(selector DatabaseSelector) *Engine {
	if !selector.Explicit {
		target := cluster.DefaultTarget
		if target == nil || target.retired || cluster.Targets[target.DatabaseName] != target {
			return nil
		}
		return target
	}
	if selector.Name == "" {
		return nil
	}
	return cluster.Targets[selector.Name]
}

// SelectDatabase resolves an exact decoded NAME, never an opaque host key.
// Physical startup still requires AdmitDatabase's exact selector recheck.
func (e *Engine) SelectDatabase(ctx context.Context, name string) (*Engine, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	target := e.Cluster.selectDatabaseLocked(DatabaseSelector{Name: name, Explicit: true})
	if target == nil {
		return nil, databaseAdmissionError("3D000", fmt.Sprintf(`database "%s" does not exist`, name))
	}
	return target, nil
}

func (e *Engine) publishDatabaseFrozenXIDLocked() {
	old, ok := e.Catalog.State.Get(e.Catalog.DatabaseAddress()).(*catalog.Database)
	if !ok || e.retired {
		return
	}
	if old.FrozenXID == e.DatabaseFrozenXID {
		return
	}
	database := *old
	database.FrozenXID = e.DatabaseFrozenXID
	next := catalog.CloneState(e.Catalog.State)
	next.SetDescriptor(database.Address(), &database)
	roots := e.Catalog.ProjectSharedLocked(next, e.Cluster.Catalogs)
	e.Catalog.PublishLocked(next)
	roots.InstallLocked()
}
