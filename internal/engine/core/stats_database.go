package core

import (
	"context"
	"fmt"
	"sort"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"time"
)

func databaseStatsKey(e *Engine) statistics.Key {
	return statistics.Key{Object: e.Catalog.Domain.Ref(0, e.Catalog.DatabaseAddress()), Category: statistics.Database}
}
func addDatabaseStats(e *Engine, s *session.Session, fact statistics.DatabaseFact) {
	if fact == (statistics.DatabaseFact{}) {
		return
	}
	if p := PayloadOf(s); p != nil && p.statsPublic {
		p.statsWriter.Add(&e.Statistics, databaseStatsKey(e), statistics.Fact{Database: fact})
	}
}

// Every cumulative first-access authority calls this with the shared engine
// mutex held, before a keyed or fixed-family read can mark a snapshot complete.
// The same cut retains peer database/subscription facts and owning defaults.
// Timestamp/clear, activity and uncached recovery-prefetch reads stay lazy.
func captureDatabaseStats(e *Engine, reader *statistics.Reader) {
	if !reader.NeedsSnapshot() {
		return
	}
	targets := make([]*Engine, 0, len(e.Cluster.Targets))
	for _, target := range e.Cluster.Targets {
		targets = append(targets, target)
	}
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].Catalog.DatabaseAddress().ObjectID < targets[j].Catalog.DatabaseAddress().ObjectID
	})
	sources := make([]statistics.CaptureSource, 0, len(targets))
	shared := e.Cluster.DefaultTarget
	sharedCaptured := false
	for _, target := range targets {
		source := statistics.CaptureSource{Provider: &target.Statistics, Database: databaseStatsKey(target), All: target == e}
		// The registry carries immutable public identity. Mirrors grant reporting
		// authority but never replace an owning provider's captured backend fact.
		target.sess.mu.Lock()
		for token, session := range target.sess.byToken {
			if p := PayloadOf(session); p != nil && p.statsPublic {
				if activity, present := e.activityProvider().LiveActivity(token); present {
					source.Owners = append(source.Owners, statistics.BackendIdentity{Token: token, Incarnation: activity.Incarnation})
				}
			}
		}
		target.sess.mu.Unlock()
		if target == shared {
			source.Shared = sharedDatabaseStatsKey(shared)
			sharedCaptured = true
		}
		sources = append(sources, source)
	}
	if !sharedCaptured {
		sources = append(sources, statistics.CaptureSource{Provider: &shared.Statistics, Database: sharedDatabaseStatsKey(shared)})
	}
	reader.Capture(sources, time.Now().UTC().Truncate(time.Microsecond))
}

// SetDatabaseRecoveryConflicts validates and atomically replaces the six
// published recovery-conflict counters for the exact catalog database name.
// Lock order is shared Engine.Mu -> leaf target Provider.mu.
func (e *Engine) SetDatabaseRecoveryConflicts(ctx context.Context, database string, conflicts statistics.DatabaseRecoveryConflicts) error {
	if err := conflicts.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	var desc *catalog.Database
	for _, d := range catalog.OfKind[*catalog.Database](e.Catalog.Current().Descriptors()) {
		if d.Name() == database {
			desc = d
			break
		}
	}
	if desc == nil {
		return fmt.Errorf("stuntgres: database %q does not exist", database)
	}
	var target *Engine
	for _, candidate := range e.Cluster.Targets {
		if candidate != nil && candidate.Catalog.DatabaseAddress() == desc.Address() {
			target = candidate
			break
		}
	}
	if target == nil {
		return fmt.Errorf("stuntgres: database %q target runtime is not registered", database)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return target.Statistics.SetDatabaseRecoveryConflicts(databaseStatsKey(target), conflicts)
}

func (r *catalogRuntime) databaseCumulativeStatisticsLocked(oid ids.OID, store *session.SettingsStore) (statistics.DatabaseFact, *Engine) {
	reader := statsReader(r.auth.Session, store)
	captureDatabaseStats(r.engine, reader)
	if oid == 0 {
		shared := r.engine.Cluster.DefaultTarget
		return reader.Read(&shared.Statistics, sharedDatabaseStatsKey(shared), time.Time{}).Database, nil
	}
	for _, target := range r.engine.Cluster.Targets {
		if target.Catalog.DatabaseAddress().ObjectID != oid {
			continue
		}
		return reader.Read(&target.Statistics, databaseStatsKey(target), time.Time{}).Database, target
	}
	return statistics.DatabaseFact{}, nil
}

func (r *catalogRuntime) DatabaseStatistics(oid ids.OID) pgcatalog.DatabaseStatisticsFact {
	// Standalone runtimes have no synchronous capture borrow. Keep membership
	// authority through both the cumulative cut and live backend enumeration.
	if !r.engineLocked {
		r.engine.Mu.Lock()
		defer r.engine.Mu.Unlock()
	}
	var result pgcatalog.DatabaseStatisticsFact
	store := r.settings
	if store == nil {
		store = r.auth.Session.Settings
	}
	store.Mu.Lock()
	result.Checksums = store.TypedValue("data_checksums").Boolean
	store.Mu.Unlock()
	var target *Engine
	result.Cumulative, target = r.databaseCumulativeStatisticsLocked(oid, store)
	if target != nil {
		target.sess.mu.Lock()
		for _, s := range target.sess.byToken {
			// Immutable publication identity: never acquire Session.Mu under sess.mu.
			if p := PayloadOf(s); p != nil && p.statsPublic {
				result.Backends++
			}
		}
		target.sess.mu.Unlock()
	}
	return result
}

func statsTransactionOutcome(t *session.TransactionOwner, committed bool) {
	p := PayloadOf(t.Session)
	if p == nil || t.Ref == (ids.TxRef{}) || p.statsOutcome == t.Ref {
		return
	}
	p.statsOutcome = t.Ref
	fact := statistics.DatabaseFact{Rollbacks: 1}
	if committed {
		fact.Commits, fact.Rollbacks = 1, 0
	}
	addDatabaseStats(EngineOf(t.Session), t.Session, fact)
}

func (h *statementHost) DatabaseStatisticsPolicy() statistics.Policy {
	// Captured metadata-only/native sources may carry a scope without a live
	// operation. They have no session-owned collection authority.
	if h == nil || h.Op == nil || h.Op.Session == nil || h.Op.EffectiveSettings() == nil {
		return statistics.Policy{}
	}
	s := h.scope()
	_, _, policy := s.Op.EffectiveSettings().StatsConfiguration()
	return policy
}
func (h *statementHost) RecordDatabaseStatistics(fact statistics.DatabaseFact) {
	if h == nil || h.Op == nil || h.Op.Session == nil {
		return
	}
	s := h.scope()
	if fact.WorkersPlanned != 0 || fact.WorkersLaunched != 0 {
		s.stmtStats.recordStatementCounters(statistics.StatementCounters{WorkersPlanned: fact.WorkersPlanned, WorkersLaunched: fact.WorkersLaunched})
	}
	addDatabaseStats(s.Engine(), s.Op.Session, fact)
}

type statsWriteUsage struct {
	started time.Time
	counts  bool
}

func (s *StatementScope) beginDatabaseWrite() statsWriteUsage {
	_, _, policy := s.Op.EffectiveSettings().StatsConfiguration()
	usage := statsWriteUsage{counts: policy.Counts}
	if policy.Counts && policy.IOTiming {
		usage.started = time.Now()
	}
	return usage
}
func (s *StatementScope) finishDatabaseWrite(usage statsWriteUsage) {
	if !usage.started.IsZero() {
		addDatabaseStats(s.Engine(), s.Op.Session, statistics.DatabaseFact{WriteTime: time.Since(usage.started)})
	}
}

func sharedDatabaseStatsKey(e *Engine) statistics.Key {
	return statistics.Key{Object: e.Catalog.Domain.Ref(0, ids.ObjectAddress{ClassID: ids.DatabaseClassID}), Category: statistics.Database}
}

// A real accepted standalone control/SQL-processing attempt can complete a
// backend command transaction without owning a visibility TransactionOwner.Ref.
// Its scope, not error text or later cleanup, is the once-only event authority.
func (s *StatementScope) statsControlOutcome(committed bool) {
	if s.outcome.statsCommand {
		return
	}
	s.outcome.statsCommand = true
	fact := statistics.DatabaseFact{Rollbacks: 1}
	if committed {
		fact.Commits, fact.Rollbacks = 1, 0
	}
	addDatabaseStats(s.Engine(), s.Op.Session, fact)
}

// AcceptEmptySQL marks a successfully parsed empty simple-query message, not
// Describe/Prepare or idle physical cleanup. An explicit transaction stays open.
func (s *StatementScope) AcceptEmptySQL() {
	if s.outcome.statsIdle && s.Owner.State == session.TxIdle && s.Op.SQLAvailable {
		s.statsControlOutcome(true)
	}
}
