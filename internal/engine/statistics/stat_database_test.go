package statistics

import (
	"math"
	"stuntgres/internal/engine/ids"
	"sync"
	"testing"
	"time"
)

func statDatabaseKey(d *ids.Domain, oid ids.OID) Key {
	return Key{Object: d.Ref(0, ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: oid}), Category: Database}
}
func TestStatDatabaseProvider(t *testing.T) {
	var domain ids.Domain
	key := statDatabaseKey(&domain, 10)
	relation := Key{Object: domain.Ref(1, ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20})}
	var p Provider
	var a, b Writer
	at := time.Unix(100, 0)
	a.Add(&p, key, Fact{Database: DatabaseFact{Inserts: 2, Updates: 1, Deletes: 1, ReadTime: 5 * time.Millisecond, WriteTime: 2 * time.Millisecond}})
	b.Add(&p, key, Fact{Database: DatabaseFact{Inserts: 1}})
	a.Flush(&p, at, true)
	b.Flush(&p, at, true)
	if got := p.Read(key).Database; got.Inserts != 3 || got.Updates != 1 || got.Deletes != 1 {
		t.Fatal(got)
	}
	if got := p.Read(key).Database; got.ReadTime != 5*time.Millisecond || got.WriteTime != 2*time.Millisecond {
		t.Fatal("independent elapsed-event arithmetic", got)
	}
	p.Retire(relation)
	if got := p.Read(key).Database.Inserts; got != 3 {
		t.Fatal("relation retirement erased database", got)
	}
	if got := p.Read(statDatabaseKey(&domain, 11)).Database; got != (DatabaseFact{}) {
		t.Fatal("cross database leak", got)
	}
	var reader Reader
	reader.Configure("snapshot", 1)
	reader.Capture([]CaptureSource{{Provider: &p, Database: key}}, at)
	a.Add(&p, key, Fact{Database: DatabaseFact{Inserts: 4}})
	// Model only the future published-only database reset boundary: no generation
	// replacement, no pending-writer or retained-reader invalidation.
	p.mu.Lock()
	generation := p.generation
	p.facts[key] = Fact{Database: DatabaseFact{ResetAt: at.Add(time.Second)}}
	p.mu.Unlock()
	if got := reader.Read(&p, key, at).Database; got.Inserts != 3 || !got.ResetAt.IsZero() {
		t.Fatal("retained capture changed", got)
	}
	a.Flush(&p, at.Add(2*time.Second), true)
	if got := p.Read(key); got.Database.Inserts != 4 || got.Database.ResetAt != at.Add(time.Second) || got.Generation != generation {
		t.Fatal("published reset lost pending", got)
	}
	reader.Clear()
	if got := reader.Read(&p, key, at.Add(2*time.Second)).Database; got.Inserts != 4 || got.ResetAt.IsZero() {
		t.Fatal(got)
	}
}
func TestStatDatabaseReader(t *testing.T) {
	var leftDomain, rightDomain ids.Domain
	left, right := statDatabaseKey(&leftDomain, 10), statDatabaseKey(&rightDomain, 11)
	var a, b Provider
	var leftWriter, rightWriter Writer
	at := time.Unix(200, 0)
	a.Reset(at)
	b.Reset(at.Add(time.Second))
	shared := statDatabaseKey(&rightDomain, 0)
	leftWriter.Add(&a, left, Fact{Database: DatabaseFact{Commits: 1}})
	leftWriter.Flush(&a, at, true)
	rightWriter.Add(&b, shared, Fact{Database: DatabaseFact{BlocksHit: 7}})
	rightWriter.Add(&b, right, Fact{Database: DatabaseFact{Commits: 2}})
	rightWriter.Flush(&b, at, true)
	var r Reader
	r.Configure("snapshot", 1)
	r.Capture([]CaptureSource{{Provider: &a, Database: left, All: true}, {Provider: &b, Database: right, Shared: shared}}, at)
	rightWriter.Add(&b, right, Fact{Database: DatabaseFact{Commits: 3}})
	rightWriter.Add(&b, shared, Fact{Database: DatabaseFact{BlocksHit: 5}})
	rightWriter.Flush(&b, at, true)
	if got := r.Read(&b, right, at).Database.Commits; got != 2 {
		t.Fatal("cross provider capture", got)
	}
	if got := r.Read(&b, shared, at).Database.BlocksHit; got != 7 {
		t.Fatal("shared fact was not captured with its provider", got)
	}
	missing := Key{Object: rightDomain.Ref(1, ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 99})}
	if got := r.Read(&b, missing, at).ResetAt; got != at.Add(time.Second) {
		t.Fatal("wrong provider missing default", got)
	}
	if r.Timestamp() != at {
		t.Fatal("capture timestamp", r.Timestamp())
	}
	r.Clear()
	r.Configure("none", 1)
	if got := r.Read(&b, right, at).Database.Commits; got != 5 {
		t.Fatal(got)
	}
}
func TestStatDatabaseDurations(t *testing.T) {
	at := time.Unix(300, 0)
	var s SessionUsage
	var total DatabaseFact
	s.Begin(at)
	total.Add(s.Transition(at.Add(2*time.Millisecond), true, false, true))
	total.Add(s.Transition(at.Add(7*time.Millisecond), false, true, true))
	total.Add(s.Transition(at.Add(13*time.Millisecond), true, false, true))
	total.Add(s.Transition(at.Add(16*time.Millisecond), false, false, true))
	total.Add(s.Transition(at.Add(20*time.Millisecond), false, false, false))
	total.Add(s.Transition(at.Add(20*time.Millisecond), false, false, false))
	if total.SessionTime != 20*time.Millisecond || total.ActiveTime != 8*time.Millisecond || total.IdleTransactionTime != 6*time.Millisecond {
		t.Fatal(total)
	}
	total.Add(s.Transition(at.Add(25*time.Millisecond), true, false, false))
	total.Add(s.Transition(at.Add(30*time.Millisecond), false, true, false))
	if total.SessionTime != 30*time.Millisecond || total.ActiveTime != 8*time.Millisecond || total.IdleTransactionTime != 6*time.Millisecond {
		t.Fatal("disabled interval reconstructed", total)
	}
}

func TestPGStatDatabaseConflictsProvider(t *testing.T) {
	var domain ids.Domain
	key := statDatabaseKey(&domain, 10)
	peer := statDatabaseKey(&domain, 11)
	relKey := Key{Object: domain.Ref(1, ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20}), Category: Relation}
	var p Provider
	var w Writer
	at := time.Unix(400, 0)
	resetAt := at.Add(time.Second)

	w.Add(&p, key, Fact{Database: DatabaseFact{Inserts: 7, Deadlocks: 3, ResetAt: resetAt}})
	w.Flush(&p, at, true)
	genBefore := p.Generation()

	vec := DatabaseRecoveryConflicts{Tablespace: 2, Lock: 3, Snapshot: 5, BufferPin: 7, Deadlock: 11, ActiveLogicalSlot: 13}
	if vec.Total() != 41 {
		t.Fatalf("expected sum 41, got %d", vec.Total())
	}
	if err := p.SetDatabaseRecoveryConflicts(key, vec); err != nil {
		t.Fatalf("valid set failed: %v", err)
	}
	if p.Generation() != genBefore {
		t.Fatalf("setter bumped generation: %d -> %d", genBefore, p.Generation())
	}
	got := p.Read(key).Database
	if got.RecoveryConflicts != vec || got.Inserts != 7 || got.Deadlocks != 3 || !got.ResetAt.Equal(resetAt) {
		t.Fatalf("setter disturbed unrelated fields: %+v", got)
	}
	if p.Read(peer).Database.RecoveryConflicts != (DatabaseRecoveryConflicts{}) {
		t.Fatalf("peer leaked: %+v", p.Read(peer).Database)
	}

	// Ordinary writer flush carries zero recovery vector and preserves installed conflicts.
	w.Add(&p, key, Fact{Database: DatabaseFact{Inserts: 4, Deadlocks: 2}})
	w.Flush(&p, at.Add(2*time.Second), true)
	got = p.Read(key).Database
	if got.RecoveryConflicts != vec || got.Inserts != 11 || got.Deadlocks != 5 {
		t.Fatalf("ordinary flush clobbered installed conflicts: %+v", got)
	}

	// Additive merge adds all six fields individually.
	var acc DatabaseFact
	acc.Add(DatabaseFact{RecoveryConflicts: vec})
	acc.Add(DatabaseFact{RecoveryConflicts: DatabaseRecoveryConflicts{Tablespace: 1, ActiveLogicalSlot: 2}})
	if acc.RecoveryConflicts != (DatabaseRecoveryConflicts{Tablespace: 3, Lock: 3, Snapshot: 5, BufferPin: 7, Deadlock: 11, ActiveLogicalSlot: 15}) {
		t.Fatalf("additive merge mismatch: %+v", acc.RecoveryConflicts)
	}

	// Validation and atomic rejection: negative, overflow, wrong category, retired key.
	invalid := []DatabaseRecoveryConflicts{
		{Tablespace: -1},
		{Lock: -1},
		{Snapshot: -1},
		{BufferPin: -1},
		{Deadlock: -1},
		{ActiveLogicalSlot: -1},
		{Tablespace: math.MaxInt64, ActiveLogicalSlot: 1},
		{Lock: math.MaxInt64 - 5, Snapshot: 6},
	}
	for _, bad := range invalid {
		if err := p.SetDatabaseRecoveryConflicts(key, bad); err == nil {
			t.Fatalf("expected error for invalid vector %+v", bad)
		}
	}
	if err := p.SetDatabaseRecoveryConflicts(relKey, vec); err == nil {
		t.Fatal("expected error for non-Database category key")
	}
	if p.Read(key).Database.RecoveryConflicts != vec {
		t.Fatalf("rejected calls mutated published vector: %+v", p.Read(key).Database.RecoveryConflicts)
	}

	// Zero-clear clears only the six counters, preserving unrelated fields and ResetAt.
	if err := p.SetDatabaseRecoveryConflicts(key, DatabaseRecoveryConflicts{}); err != nil {
		t.Fatalf("zero-clear failed: %v", err)
	}
	got = p.Read(key).Database
	if got.RecoveryConflicts != (DatabaseRecoveryConflicts{}) || got.Inserts != 11 || got.Deadlocks != 5 || !got.ResetAt.Equal(resetAt) {
		t.Fatalf("zero-clear disturbed unrelated fields: %+v", got)
	}

	// Retired key rejects setter.
	p.Retire(peer)
	if err := p.SetDatabaseRecoveryConflicts(peer, vec); err == nil {
		t.Fatal("expected error on retired key")
	}

	// Concurrent set, read, and replace safety.
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 50 {
				v := DatabaseRecoveryConflicts{Tablespace: int64(id), Lock: int64(j)}
				_ = p.SetDatabaseRecoveryConflicts(key, v)
				_ = p.Read(key)
				if j%25 == 0 {
					p.Replace(at.Add(time.Duration(j)*time.Second), nil)
				}
			}
		}(i)
	}
	wg.Wait()
}
