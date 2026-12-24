package tables_test

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/util"
)

// storeMaps holds the four published maps of a Store.
type storeMaps struct {
	relations map[ids.ObjectAddress]*storage.Relation
	roots     map[ids.ObjectAddress]*storage.IndexRoot
	metadata  map[ids.ObjectAddress]*storage.RelationMetadata
	sequences map[ids.ObjectAddress]*storage.SequenceGenerator
}

func captureStoreMaps(e *core.Engine) storeMaps {
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return storeMaps{e.Storage.Relations, e.Storage.IndexRoots, e.Storage.RelationMetadata, e.Storage.Sequences}
}

func (m storeMaps) clone() storeMaps {
	return storeMaps{maps.Clone(m.relations), maps.Clone(m.roots), maps.Clone(m.metadata), maps.Clone(m.sequences)}
}

// differences names the maps that do not have the same entries in m and other.
func (m storeMaps) differences(other storeMaps) []string {
	var names []string
	for _, field := range []struct {
		name  string
		equal bool
	}{
		{"Relations", maps.Equal(m.relations, other.relations)},
		{"IndexRoots", maps.Equal(m.roots, other.roots)},
		{"RelationMetadata", maps.Equal(m.metadata, other.metadata)},
		{"Sequences", maps.Equal(m.sequences, other.sequences)},
	} {
		if !field.equal {
			names = append(names, field.name)
		}
	}
	return names
}

// A publication may read a map that it captured under Engine.Mu after it
// released the mutex. So no statement may change a map that was installed.
func TestPublishedMapsKeepTheirContents(t *testing.T) {
	const importStatistics = "SELECT pg_restore_relation_stats('schemaname','public','relname','t','relpages',7::integer,'reltuples',70::real)"
	table := []string{
		"CREATE TABLE t(id integer, k integer, a integer[])",
		"INSERT INTO t SELECT i, i % 7, ARRAY[i, i + 1] FROM generate_series(1, 300) i",
		"CREATE INDEX t_btree ON t(k)",
		"CREATE INDEX t_hash ON t USING hash(k)",
		"CREATE INDEX t_brin ON t USING brin(id) WITH (pages_per_range = 1, autosummarize = off)",
		"CREATE INDEX t_gin ON t USING gin(a)",
		"INSERT INTO t SELECT i, i % 7, ARRAY[i, i + 1] FROM generate_series(301, 900) i",
		"DELETE FROM t WHERE k = 3",
	}
	view := append(table[:len(table):len(table)], "CREATE MATERIALIZED VIEW m AS SELECT id, k FROM t", "CREATE UNIQUE INDEX m_id ON m(id)", "INSERT INTO t VALUES (1000, 1, '{1}')")
	serial := []string{"CREATE TABLE s(id serial, v integer)", "INSERT INTO s(v) VALUES (1), (2)"}
	sequence := []string{"CREATE SEQUENCE q"}
	analyzed := append(table[:len(table):len(table)], "CREATE TABLE analyzed(id integer)", "ANALYZE analyzed")
	// CLUSTER rebuilds only an index whose expression changed its meaning.
	clustered := append(table[:len(table):len(table)],
		"CREATE FUNCTION public.cluster_key(integer) RETURNS integer LANGUAGE SQL IMMUTABLE AS $$SELECT 0; SELECT $1$$",
		"CREATE INDEX t_key ON t(public.cluster_key(k))",
		"CREATE OR REPLACE FUNCTION public.cluster_key(integer) RETURNS integer LANGUAGE SQL IMMUTABLE AS $$SELECT 0; SELECT $1+1$$")
	run := func(command string) func(*testing.T, *core.Engine, *session.Session) {
		return func(t *testing.T, _ *core.Engine, s *session.Session) { enginetest.SessionSQL(t, s, command) }
	}
	for _, tc := range []struct {
		name  string
		setup []string
		act   func(*testing.T, *core.Engine, *session.Session)
	}{
		{"vacuum_full", table, run("VACUUM FULL t")},
		{"vacuum", table, run("VACUUM t")},
		{"vacuum_full_imported_statistics", append(table[:len(table):len(table)], importStatistics), run("VACUUM FULL t")},
		{"vacuum_imported_statistics", append(table[:len(table):len(table)], importStatistics), run("VACUUM t")},
		{"analyze", analyzed, run("ANALYZE t")},
		{"brin_summarize", table, run("SELECT brin_summarize_new_values('t_brin')")},
		{"brin_desummarize", append(table[:len(table):len(table)], "SELECT brin_summarize_new_values('t_brin')"), run("SELECT brin_desummarize_range('t_brin', 0)")},
		{"gin_clean_pending_list", table, run("SELECT gin_clean_pending_list('t_gin')")},
		{"create_sequence", sequence, run("CREATE SEQUENCE other")},
		{"alter_sequence", sequence, run("ALTER SEQUENCE q RESTART WITH 5")},
		{"drop_sequence", sequence, run("DROP SEQUENCE q")},
		{"create_serial_table", serial, run("CREATE TABLE other(id serial PRIMARY KEY)")},
		{"drop_serial_table", serial, run("DROP TABLE s")},
		{"truncate_restart_identity", serial, run("TRUNCATE s RESTART IDENTITY")},
		{"insert", table, run("INSERT INTO t VALUES (2000, 1, '{1}')")},
		{"cluster", clustered, run("CLUSTER t USING t_key")},
		{"reindex", table, run("REINDEX TABLE t")},
		{"reindex_concurrently", table, run("REINDEX TABLE CONCURRENTLY t")},
		{"alter_table_rewrite", table, run("ALTER TABLE t ALTER COLUMN k TYPE bigint")},
		{"refresh", view, run("REFRESH MATERIALIZED VIEW m")},
		{"refresh_concurrently", view, run("REFRESH MATERIALIZED VIEW CONCURRENTLY m")},
		{"end_of_temporary_session", table, func(t *testing.T, e *core.Engine, _ *session.Session) {
			// The capture precedes this function, so the temporary objects are
			// created and removed after it.
			s, err := enginetest.OpenSession(context.Background(), e, session.SessionStart{ID: enginetest.NextSessionID()})
			if err != nil {
				t.Fatal(err)
			}
			enginetest.SessionSQL(t, s, "CREATE TEMP TABLE tt(id serial PRIMARY KEY)")
			enginetest.SessionSQL(t, s, "ANALYZE t")
			before := captureStoreMaps(e)
			contents := before.clone()
			s.RequestEnd(session.CleanClose)
			if err := s.WaitEnd(context.Background()); err != nil {
				t.Fatal(err)
			}
			if changed := before.differences(contents); changed != nil {
				t.Errorf("the end of the session changed the published maps %v in place", changed)
			}
			if captureStoreMaps(e).differences(contents) == nil {
				t.Error("the end of the session published nothing")
			}
		}},
		{"restore", append(table[:len(table):len(table)], serial...), func(t *testing.T, e *core.Engine, _ *session.Session) {
			script := "CREATE TABLE r(id integer); INSERT INTO r VALUES (1); CREATE SEQUENCE rs; CREATE INDEX r_brin ON r USING brin(id)"
			if err := engine.Restore(context.Background(), e, strings.NewReader(script)); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine.New()
			owner, actor := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			for _, q := range tc.setup {
				enginetest.SessionSQL(t, owner, q)
			}
			captured := captureStoreMaps(e)
			contents := captured.clone()
			tc.act(t, e, actor)
			if changed := captured.differences(contents); changed != nil {
				t.Errorf("published maps %v changed in place", changed)
			}
			if captureStoreMaps(e).differences(contents) == nil {
				t.Error("the command published nothing")
			}
		})
	}
}

// A commit builds its index roots without the mutex. Maintenance of an index of
// another table that is published meanwhile must survive the commit.
func TestCommitKeepsMaintenanceOfOtherIndexes(t *testing.T) {
	for _, tc := range []struct{ name, command string }{
		{"brin_summarize", "SELECT brin_summarize_new_values('other_brin')"},
		{"vacuum", "VACUUM other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine.New()
			writer, maintainer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			for _, q := range []string{
				"CREATE TABLE written(id integer, a integer[])",
				"CREATE INDEX written_gin ON written USING gin(a)",
				"CREATE TABLE other(id integer)",
				"CREATE INDEX other_brin ON other USING brin(id) WITH (pages_per_range = 1, autosummarize = off)",
				"INSERT INTO other SELECT generate_series(1, 2000)",
				"DELETE FROM other WHERE id % 2 = 0",
				"BEGIN",
				"INSERT INTO written VALUES (1, '{2}')",
			} {
				enginetest.SessionSQL(t, writer, q)
			}
			address := enginetest.CatalogRef(t, e, e.CatalogRead(), "other_brin").Address
			before := captureStoreMaps(e).roots[address]
			pause := util.NewExecutionPause("gin.publication.prepared")
			defer pause.Resume()
			await := enginetest.ExecuteAsync(t, e, writer, util.WithExecutionPause(context.Background(), pause), "COMMIT")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := pause.Wait(ctx); err != nil {
				t.Fatal("the commit did not prepare its index roots:", err)
			}
			enginetest.SessionSQL(t, maintainer, tc.command)
			maintained := captureStoreMaps(e).roots[address]
			if maintained == before {
				t.Fatal("the maintenance installed no index root")
			}
			pause.Resume()
			if _, err := await(); err != nil {
				t.Fatal(err)
			}
			if captureStoreMaps(e).roots[address] != maintained {
				t.Error("the commit replaced the maintained index root")
			}
		})
	}
}
