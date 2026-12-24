package reference_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

// Maintenance and rewrites of some tables run beside writers and DDL on other
// tables. No table is shared by two sessions, so no statement waits for a lock,
// and each publication may meet every other. With -race the test also proves
// that the publications do not touch each other's state.
func TestReferenceMaintenanceBesidePublications(t *testing.T) {
	const rounds, maintenance = 60, 25
	repeat := func(n int, statements func(i int) []string) []string {
		var all []string
		for i := 1; i <= n; i++ {
			all = append(all, statements(i)...)
		}
		return all
	}
	sessions := []struct {
		table      string
		statements []string
		rows       string // count, sum(id) and sum(v) at the end
	}{
		{"mp_auto1", repeat(rounds, func(i int) []string {
			return []string{fmt.Sprintf("INSERT INTO mp_auto1 VALUES (%d, 0)", 10+i), fmt.Sprintf("UPDATE mp_auto1 SET v = v + 1 WHERE id = %d", 10+i)}
		}), "70 2485 70"},
		{"mp_auto2", repeat(rounds, func(i int) []string {
			return []string{fmt.Sprintf("INSERT INTO mp_auto2 VALUES (%d, 0)", 10+i), fmt.Sprintf("UPDATE mp_auto2 SET v = v + 1 WHERE id = %d", 10+i)}
		}), "70 2485 70"},
		{"mp_block", repeat(rounds, func(i int) []string {
			return []string{"BEGIN", fmt.Sprintf("INSERT INTO mp_block VALUES (%d, 0)", 10+i), "UPDATE mp_block SET v = v + 1 WHERE id = 1", "COMMIT"}
		}), "70 2485 70"},
		{"mp_ddl", repeat(rounds/2, func(i int) []string {
			return []string{
				"CREATE TABLE mp_new (id serial PRIMARY KEY, v int)", "CREATE INDEX mp_new_v ON mp_new (v)",
				"INSERT INTO mp_new (v) VALUES (1), (2)", "CREATE SEQUENCE mp_seq", "DROP SEQUENCE mp_seq",
				"INSERT INTO mp_ddl SELECT 1 + (SELECT count(*) FROM mp_ddl), sum(v) FROM mp_new", "DROP TABLE mp_new",
			}
		}), "40 820 100"},
		{"mp_full", repeat(maintenance*4, func(int) []string {
			return []string{"UPDATE mp_full SET v = v + 1 WHERE id = 1", "VACUUM FULL mp_full"}
		}), "10 55 110"},
		{"mp_cluster", repeat(maintenance, func(int) []string {
			return []string{"UPDATE mp_cluster SET v = v + 1 WHERE id = 1", "CLUSTER mp_cluster USING mp_cluster_v"}
		}), "10 55 35"},
		{"mp_reindex", repeat(maintenance, func(int) []string {
			return []string{"UPDATE mp_reindex SET v = v + 1 WHERE id = 1", "REINDEX TABLE mp_reindex"}
		}), "10 55 35"},
		{"mp_truncate", repeat(maintenance, func(i int) []string {
			return []string{"TRUNCATE mp_truncate", fmt.Sprintf("INSERT INTO mp_truncate SELECT i, %d FROM generate_series(1, 10) i", i)}
		}), "10 55 250"},
		{"mp_alter", repeat(maintenance, func(i int) []string {
			return []string{"UPDATE mp_alter SET v = v + 1 WHERE id = 1", "ALTER TABLE mp_alter ALTER COLUMN v TYPE " + []string{"int", "bigint"}[i%2]}
		}), "10 55 35"},
	}
	snapshotScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		observer := snapshotConn(t, p, b)
		for _, s := range sessions {
			for _, q := range []string{
				"CREATE TABLE " + s.table + " (id int PRIMARY KEY, v int)",
				"CREATE INDEX " + s.table + "_v ON " + s.table + " (v)",
				"INSERT INTO " + s.table + " SELECT i, 1 FROM generate_series(1, 10) i",
			} {
				if _, err := observer.ExecContext(p.Ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
		}
		joins := make([]func() fixture.RelationOutcome, len(sessions))
		for i, s := range sessions {
			conn := snapshotConn(t, p, b)
			joins[i] = fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
				for _, q := range s.statements {
					if _, err := conn.ExecContext(ctx, q); err != nil {
						return fixture.RelationOutcome{Err: fmt.Errorf("%s: %w", q, err)}
					}
				}
				return fixture.RelationOutcome{}
			}, 2*time.Minute)
		}
		for i, join := range slices.Backward(joins) {
			if out := join(); out.Err != nil {
				t.Errorf("session of %s: %v", sessions[i].table, out.Err)
			}
		}
		for _, s := range sessions {
			var got string
			q := "SELECT concat_ws(' ', count(*), sum(id), sum(v)) FROM " + s.table
			if err := observer.QueryRowContext(p.Ctx, q).Scan(&got); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			if got != s.rows {
				t.Errorf("%s has count, ids and values %q, want %q", s.table, got, s.rows)
			}
		}
	})
}
