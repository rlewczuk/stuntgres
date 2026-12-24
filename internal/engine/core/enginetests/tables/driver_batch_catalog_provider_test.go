package tables_test

import (
	"context"
	"database/sql/driver"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func TestDriverBatchCatalogInitialTablesAndProviders(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(map[bool]string{false: "rollback", true: "commit"}[commit], func(t *testing.T) {
			e := engine.New()
			s := enginetest.StartSession(t, e, nil)
			before, frontier := e.Catalog.State, e.Visibility.CommitSeq()
			original := e.Catalog.Providers[ids.RelationClassID]
			defer func() { e.Catalog.Providers[ids.RelationClassID] = original }()
			calls := 0
			e.Catalog.Providers[ids.RelationClassID] = alterSchemaCandidateProvider{original, func(candidate catalog.Read) {
				calls++
				if !e.Mu.TryLock() {
					t.Error("catalog provider under Engine.mu")
				} else {
					if e.Catalog.State != before || e.Visibility.CommitSeq() != frontier {
						t.Error("utility escaped before final publication")
					}
					e.Mu.Unlock()
				}
				if !s.Mu.TryLock() {
					t.Error("catalog provider under Session.mu")
				} else {
					s.Mu.Unlock()
				}
				if !s.Transactions.Mu.TryLock() {
					t.Error("catalog provider under transaction owner mutex")
				} else {
					s.Transactions.Mu.Unlock()
				}
				if candidate.State() == before {
					t.Error("provider received committed root instead of full private candidate")
				}
			}}
			m := batchUnitStart(t, s, context.Background())
			defer m.end(context.Canceled)
			for _, q := range []string{"CREATE SEQUENCE batch_s START 5", "CREATE TABLE ct AS SELECT nextval('batch_s') AS x", "CREATE MATERIALIZED VIEW mv AS SELECT x FROM ct", "ALTER TABLE ct ADD y INT DEFAULT 4", "CREATE UNIQUE INDEX ci ON ct(x)", "COMMENT ON COLUMN ct.y IS 'pending'"} {
				if _, err := m.step(enginetest.Statement(t, q)); err != nil {
					t.Fatal(q, err)
				}
			}
			result, err := m.step(enginetest.Statement(t, "SELECT x,y FROM ct"))
			if err != nil {
				t.Fatal(err)
			}
			defer result.Rows.Close()
			s.Transactions.Mu.Lock()
			c := s.Transactions.Journal()
			writes := s.Transactions.Writes
			s.Transactions.Mu.Unlock()
			e.Mu.Lock()
			private := e.PrivateCatalogLocked(c)
			e.Mu.Unlock()
			ns := private.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "public"})
			ct := private.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: "ct"})
			mv := private.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: "mv"})
			seq := private.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: "batch_s"})
			idx := private.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: "ci"})
			if c == nil || ct == (ids.ObjectAddress{}) || mv == (ids.ObjectAddress{}) || seq == (ids.ObjectAddress{}) || idx == (ids.ObjectAddress{}) || c.Generators[seq] == nil || c.Storage[ct].Shape.Original != nil || c.Storage[mv].Shape.Original != nil || len(c.Storage[ct].Shape.Replacement.Versions) != 0 || len(c.Storage[mv].Shape.Replacement.Versions) != 0 || len(writes[ct]) != 1 || len(writes[mv]) != 1 || len(index.JournalIndexesOrZero(c).UniqueRoots[idx].Entries) != 0 || calls == 0 {
				t.Fatalf("catalog stage fields or initial rows omitted: ct=%v mv=%v sequence=%v index=%v generator=%v ctShape=%+v mvShape=%+v ctWrites=%d mvWrites=%d indexRoot=%v calls=%d", ct, mv, seq, idx, c.Generators[seq], c.Storage[ct], c.Storage[mv], len(writes[ct]), len(writes[mv]), index.JournalIndexesOrZero(c).UniqueRoots[idx], calls)
			}
			// CREATE of one index on a private parent captures committed storage
			// absence, not REINDEX TABLE's committed membership-set authority.
			absence := false
			for _, f := range catalogFencesOf[session.StorageReadFence](c) {
				if f.Address() == ct && f.Matches(nil) {
					absence = true
				}
			}
			if !absence {
				t.Fatal("new-index committed source-absence fence omitted")
			}
			if e.Catalog.State != before || e.Visibility.CommitSeq() != frontier || e.Storage.Relations[ct] != nil || e.Storage.Relations[mv] != nil || e.Storage.Sequences[seq] != nil {
				t.Fatal("initial data or generators published before end")
			}
			if commit {
				if err = m.end(nil); err != nil {
					t.Fatal(err)
				}
			} else {
				_, err = m.step(enginetest.Statement(t, "SELECT missing"))
				if err == nil {
					t.Fatal("missing suffix failure")
				}
				if end := m.end(err); end != err {
					t.Fatal(end)
				}
			}
			e.Catalog.Providers[ids.RelationClassID] = original
			if got := enginetest.Tuples(result); !reflect.DeepEqual(got, [][]driver.Value{{int64(5), int64(4)}}) {
				t.Fatal("private initial rows and row-shape result", got)
			}
			if commit {
				if e.Visibility.CommitSeq() != frontier+1 || len(e.Storage.Relations[ct].Versions) != 1 || len(e.Storage.Relations[mv].Versions) != 1 || e.Storage.Sequences[seq] == nil || len(e.Storage.IndexRoots[idx].Entries) != 1 {
					t.Fatal("joint initial rows/shape/sequence/index installation")
				}
				enginetest.TransactionRows(t, s, "SELECT x FROM ct", 5)
				enginetest.TransactionRows(t, s, "SELECT x FROM mv", 5)
			} else {
				if e.Catalog.State != before || e.Visibility.CommitSeq() != frontier || e.Storage.Relations[ct] != nil || e.Storage.Relations[mv] != nil || e.Storage.Sequences[seq] != nil || e.Storage.IndexRoots[idx] != nil {
					t.Fatal("initial table or provider result escaped rollback")
				}
			}
		})
	}
}

type alterSchemaCandidateProvider struct {
	catalog.Provider
	inspect func(catalog.Read)
}

func (p alterSchemaCandidateProvider) Validate(v catalog.Read, d catalog.Descriptor) error {
	p.inspect(v)
	return p.Provider.Validate(v, d)
}

// catalogFencesOf returns the journal's fences of type F in recording order.
func catalogFencesOf[F session.Fence](c *session.Journal) []F {
	var out []F
	for _, f := range c.Fences {
		if typed, ok := f.(F); ok {
			out = append(out, typed)
		}
	}
	return out
}

func batchUnitStart(t *testing.T, s *session.Session, ctx context.Context) *batchUnitMessage {
	t.Helper()
	op, _, err := s.AcquireCommand(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := core.EngineOf(s).StartStatement(op)
	if err != nil {
		op.Done()
		t.Fatal(err)
	}
	if err = scope.RetainMessage(); err != nil {
		_ = scope.Finish(err)
		op.Done()
		t.Fatal(err)
	}
	return &batchUnitMessage{scope: scope, op: op}
}

type batchUnitMessage struct {
	scope  *core.StatementScope
	op     *session.Operation
	ended  bool
	result error
}

func (m *batchUnitMessage) step(stmt parser.Statement) (core.Result, error) {
	if m.scope.Finished {
		next, err := m.scope.NextStatement()
		if err != nil {
			return core.Result{}, err
		}
		m.scope = next
	}
	result, err := m.scope.Execute(stmt, 0, nil)
	finish := m.scope.Finish(err)
	if err == nil {
		err = finish
	}
	return result, err
}

func (m *batchUnitMessage) end(err error) error {
	if !m.ended {
		m.result = m.scope.FinishMessage(err)
		m.ended = true
		m.op.Done()
	}
	return m.result
}
