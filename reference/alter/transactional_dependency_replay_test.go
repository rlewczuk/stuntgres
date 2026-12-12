package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceTransactionalDependencyReplay(t *testing.T) {
	for _, route := range []struct {
		name string
		held bool
	}{
		{"Direct", false},
		{"Held", true},
	} {
		t.Run(route.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, backend := range p.Backends() {
				t.Run(backend.Name, func(t *testing.T) {
					transactionalDependencyReplay(t, fixture.NewControlsReferenceFixture(t, p, backend.PG), route.held)
				})
			}
		})
	}
}

func transactionalDependencyReplay(t *testing.T, f fixture.ControlsReferenceFixture, held bool) {
	t.Helper()
	control := func(query string) {
		t.Helper()
		f.Exec(t, f.A, query, false, 0)
	}
	transaction := func(end string, body func(func(fixture.Step))) {
		t.Helper()
		control("BEGIN")
		runDependencyReplaySteps(t, f, held, body)
		control(end)
		f.NoticesWant(t, "", "")
	}
	scratchCount := func(want int64) fixture.Step {
		return fixture.Select(`SELECT count(*) FROM pg_class
WHERE relnamespace='public'::regnamespace AND relname IN ('replay_scratch','replay_seq')`,
			[]string{"count"}, []string{"INT8"}, [][]any{{want}})
	}
	liveRows := func(v int64, valueType string) fixture.Step {
		return fixture.Select("SELECT * FROM replay_live ORDER BY id",
			[]string{"id", "v"}, []string{"INT4", valueType}, [][]any{{int64(7), v}})
	}
	setLive := func(v int64) fixture.Step {
		return fixture.Exec("UPDATE replay_live SET v=$1 WHERE id=7", 1, v)
	}
	checkPeer := func(v int64, valueType, catalogType string) {
		t.Helper()
		fixture.RunStep(t, f.Pair.Ctx, f.B, f.Recorder, liveRows(v, valueType))
		fixture.RunStep(t, f.Pair.Ctx, f.B, f.Recorder, fixture.Select(`
SELECT attname, atttypid::regtype::text AS type_name, attnotnull
FROM pg_attribute
WHERE attrelid='public.replay_live'::regclass AND attnum>0 AND NOT attisdropped
ORDER BY attnum`, []string{"attname", "type_name", "attnotnull"}, []string{"NAME", "TEXT", "BOOL"},
			[][]any{{"id", "integer", true}, {"v", catalogType, true}}))
		fixture.RunStep(t, f.Pair.Ctx, f.B, f.Recorder, scratchCount(0))
		f.NoticesWant(t, "", "")
	}

	createScratch := func(run func(fixture.Step)) {
		t.Helper()
		run(fixture.Exec("CREATE TABLE replay_scratch(id integer NOT NULL, marker integer)", 0))
		run(fixture.Exec("CREATE SEQUENCE replay_seq", 0))
	}
	cycles := func(run func(fixture.Step), n int) {
		t.Helper()
		for i := range n {
			createScratch(run)
			if i == 0 {
				run(fixture.Exec("INSERT INTO replay_scratch VALUES (1,9)", 1))
			}
			run(fixture.Exec("ALTER TABLE replay_scratch ALTER COLUMN marker TYPE bigint USING marker::bigint", 0))
			if i == 0 {
				run(fixture.Select("SELECT * FROM replay_scratch ORDER BY id", []string{"id", "marker"},
					[]string{"INT4", "INT8"}, [][]any{{int64(1), int64(9)}}))
			}
			run(fixture.Exec("ALTER TABLE replay_scratch DROP COLUMN marker RESTRICT", 0))
			run(fixture.Exec("DROP SEQUENCE replay_seq RESTRICT", 0))
			run(fixture.Exec("DROP TABLE replay_scratch RESTRICT", 0))
			run(scratchCount(0))
		}
	}

	control("CREATE TABLE replay_live(id integer NOT NULL, v integer NOT NULL)")
	f.Exec(t, f.A, "INSERT INTO replay_live VALUES (7,11)", false, 1)
	checkPeer(11, "INT4", "integer")

	// Forty six-DDL cycles before the first rollback; replay the same twenty
	// cycles after it. Observe private state only on the owning connection.
	transaction("COMMIT", func(run func(fixture.Step)) {
		t.Helper()
		cycles(run, 20)
		run(setLive(12))
		control("SAVEPOINT replay_mark")
		cycles(run, 20)
		run(setLive(99))
		createScratch(run)
		run(scratchCount(2))
		run(liveRows(99, "INT4"))

		control("ROLLBACK TO SAVEPOINT replay_mark")
		run(liveRows(12, "INT4"))
		run(scratchCount(0))
		cycles(run, 20)
		run(setLive(13))
		control("RELEASE SAVEPOINT replay_mark")
	})
	checkPeer(13, "INT4", "integer")

	transaction("ROLLBACK", func(run func(fixture.Step)) {
		t.Helper()
		createScratch(run)
		run(setLive(14))
		run(scratchCount(2))
		run(liveRows(14, "INT4"))
	})
	checkPeer(13, "INT4", "integer")

	transaction("COMMIT", func(run func(fixture.Step)) {
		t.Helper()
		cycles(run, 40)
		run(fixture.Exec("ALTER TABLE replay_live ALTER COLUMN v TYPE bigint USING v::bigint", 0))
		run(setLive(15))
	})
	checkPeer(15, "INT8", "bigint")
}

func runDependencyReplaySteps(t *testing.T, f fixture.ControlsReferenceFixture, held bool, body func(func(fixture.Step))) {
	t.Helper()
	var handles map[string]fixture.HeldStatement
	if held {
		handles = make(map[string]fixture.HeldStatement)
		defer func() {
			for query, handle := range handles {
				if err := handle.Statement.Close(); err != nil {
					t.Errorf("close held %q: %v", query, err)
				}
			}
		}()
	}
	body(func(step fixture.Step) {
		t.Helper()
		var executor fixture.Executor = f.A
		if held {
			handle, ok := handles[step.Query]
			if !ok {
				// The scratch DML must first be prepared while its table exists.
				// Keep the handle across later drops, recreates and rollback-to.
				stmt, err := f.A.PrepareContext(f.Pair.Ctx, step.Query)
				if err != nil {
					t.Fatalf("prepare held %q: %v", step.Query, err)
				}
				handle = fixture.HeldStatement{Executor: f.A, Statement: stmt, SQL: step.Query}
				handles[step.Query] = handle
			}
			executor = handle
		}
		fixture.RunStep(t, f.Pair.Ctx, executor, f.Recorder, step)
	})
}
