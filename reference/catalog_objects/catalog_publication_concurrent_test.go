package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const publicationDisableDO = `DO $$
DECLARE
    table_record record;
BEGIN
    FOR table_record IN
        SELECT table_schema, table_name
        FROM information_schema.tables
        WHERE table_schema NOT IN ('pg_catalog', 'information_schema')
        AND table_type = 'BASE TABLE'
    LOOP
        EXECUTE format('ALTER TABLE %I.%I DISABLE TRIGGER ALL',
                    table_record.table_schema,
                    table_record.table_name);
    END LOOP;
END;
$$;`

const (
	publicationLockA = "pub_lock_a"
	publicationLockB = "pub_lock_b"
	publicationAudit = "pub_audit"
	publicationKeep  = "pub_keep"
)

// The lock targets are outside every RI chain. Each table has one user
// trigger, except the first lock target, which exercises all four timings.
var publicationTables = []string{
	"pub_audit", "pub_c1_a", "pub_c1_b", "pub_c1_c", "pub_c2_a", "pub_c2_b", "pub_c2_c",
	"pub_c3_a", "pub_c3_b", "pub_c3_c", "pub_lock_a", "pub_lock_b", "pub_pad_01",
	"pub_pad_02", "pub_pad_03", "pub_pad_04", "pub_pad_05", "pub_pad_06", "pub_pad_07",
	"pub_pad_08", "pub_pad_09", "pub_pad_10", "pub_pad_11", "pub_pad_12",
}

var publicationFKs = []struct{ child, name, parent string }{
	{"pub_c1_b", "pub_fk_c1_ab", "pub_c1_a"}, {"pub_c1_c", "pub_fk_c1_bc", "pub_c1_b"},
	{"pub_c2_b", "pub_fk_c2_ab", "pub_c2_a"}, {"pub_c2_c", "pub_fk_c2_bc", "pub_c2_b"},
	{"pub_c3_b", "pub_fk_c3_ab", "pub_c3_a"}, {"pub_c3_c", "pub_fk_c3_bc", "pub_c3_b"},
}

func TestReferenceCatalogPublicationConcurrentTriggerDisable(t *testing.T) {
	var databases []string
	fixture.DatabaseReferenceCleanup(t, &databases)
	fixture.SchemaReferenceCleanup(t, "publication_river_a", "publication_river_b", "publication_enum", "publication_consumer")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := publicationCluster{p, b, &databases, "pub_template_" + b.Name}
			var templateAttempted, templateReady bool
			for _, leaf := range []struct {
				name string
				run  func(*testing.T, publicationCluster)
			}{
				{"same-database", publicationSameDatabase}, {"cross-database", publicationCrossDatabase},
				{"cancel-after-progress", publicationCancel}, {"commit-visibility", publicationVisibility},
				{"real-lock-conflict", publicationConflict},
			} {
				t.Run(leaf.name, func(t *testing.T) {
					if !templateAttempted {
						templateAttempted = true
						c.makeTemplate(t)
						templateReady = true
					}
					if !templateReady {
						t.Fatal("shared publication template setup failed")
					}
					leaf.run(t, c)
				})
			}
			t.Run("river-disjoint-commit", func(t *testing.T) { publicationDisjointCommit(t, p.Ctx, b) })
			t.Run("enum-trigger-overlap", func(t *testing.T) { publicationEnumTriggerOverlap(t, p.Ctx, b) })
		})
	}
}

type publicationCluster struct {
	p         *fixture.Pair
	backend   fixture.Backend
	databases *[]string
	template  string
}

func (c publicationCluster) create(t *testing.T, name, template string) {
	t.Helper()
	*c.databases = append(*c.databases, name)
	query := "CREATE DATABASE " + name
	if template != "" {
		query += " TEMPLATE " + template
	}
	publicationExec(t, c.p.Ctx, c.backend.DB, query)
}

func (c publicationCluster) clone(t *testing.T, name string) (string, *sql.DB) {
	t.Helper()
	name = "pub_" + c.backend.Name + "_" + name
	c.create(t, name, c.template)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := c.backend.DB.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
			t.Errorf("drop clone %s: %v", name, err)
		}
	})
	pool, _, _ := fixture.DatabaseScenarioPool(t, c.p, c.backend.PG, name, "")
	return name, pool
}

func (c publicationCluster) makeTemplate(t *testing.T) {
	t.Helper()
	ctx := c.p.Ctx
	c.create(t, c.template, "")
	pool, _, _ := fixture.DatabaseScenarioPool(t, c.p, c.backend.PG, c.template, "")
	// No physical connection can remain on the template when cloning begins.
	defer pool.Close()
	conn := publicationConn(t, ctx, pool)
	defer conn.Close()
	for i, table := range publicationTables {
		publicationExec(t, ctx, conn, "CREATE TABLE public."+table+" (id integer PRIMARY KEY, v integer NOT NULL)")
		publicationExec(t, ctx, conn, fmt.Sprintf("INSERT INTO public.%s VALUES (1,%d)", table, 100+i))
	}
	for _, fk := range publicationFKs {
		publicationExec(t, ctx, conn, "ALTER TABLE public."+fk.child+" ADD CONSTRAINT "+fk.name+" FOREIGN KEY (id) REFERENCES public."+fk.parent+" (id)")
	}
	publicationExec(t, ctx, conn, `CREATE FUNCTION public.pub_noop() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$`)
	publicationExec(t, ctx, conn, `CREATE FUNCTION public.pub_count() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO public.pub_audit VALUES (TG_ARGV[0]::integer,42);
  IF TG_LEVEL = 'ROW' THEN RETURN NEW; END IF;
  RETURN NULL;
END$$`)
	for _, table := range publicationTables {
		if table != publicationLockA {
			publicationExec(t, ctx, conn, "CREATE TRIGGER pub_keep BEFORE INSERT ON public."+table+" FOR EACH ROW EXECUTE FUNCTION public.pub_noop()")
		}
	}
	for _, trigger := range []string{
		"pub_after_row AFTER INSERT ON public.pub_lock_a FOR EACH ROW EXECUTE FUNCTION public.pub_count('11')",
		"pub_after_stmt AFTER INSERT ON public.pub_lock_a FOR EACH STATEMENT EXECUTE FUNCTION public.pub_count('12')",
		"pub_before_row BEFORE INSERT ON public.pub_lock_a FOR EACH ROW EXECUTE FUNCTION public.pub_count('13')",
		"pub_keep BEFORE INSERT ON public.pub_lock_a FOR EACH STATEMENT EXECUTE FUNCTION public.pub_count('14')",
	} {
		publicationExec(t, ctx, conn, "CREATE TRIGGER "+trigger)
	}
	publicationState(t, ctx, conn, "O", "", "", 110)
	publicationAuditWrite(t, ctx, conn, []int{1, 11, 12, 13, 14})
}

func publicationSameDatabase(t *testing.T, c publicationCluster) {
	_, pool := c.clone(t, "same")
	ctx := c.p.Ctx
	peer := publicationConn(t, ctx, pool)
	for cycle := 1; cycle <= 3; cycle++ {
		t.Run(fmt.Sprintf("cycle-%02d", cycle), func(t *testing.T) {
			for _, table := range publicationTables {
				publicationExec(t, ctx, peer, "ALTER TABLE public."+table+" ENABLE TRIGGER ALL")
			}
			publicationState(t, ctx, peer, "O", "", "", 110)
			var ops []func(context.Context) error
			for i := range 4 {
				worker := publicationConn(t, ctx, pool)
				ops = append(ops, publicationOperation(t, ctx, worker, publicationDisableDO, i == 0))
			}
			workers := publicationLaunch(ctx, ops...)
			defer workers.stop()
			workers.start(t)
			for i := range ops {
				publicationOK(t, workers.join(t, i), fmt.Sprintf("worker %d DO", i+1))
			}
			publicationState(t, ctx, peer, "D", "", "", 110)
			publicationAuditWrite(t, ctx, peer, []int{1})
		})
	}
}

func publicationCrossDatabase(t *testing.T, c publicationCluster) {
	for cycle := 1; cycle <= 10; cycle++ {
		t.Run(fmt.Sprintf("cycle-%02d", cycle), func(t *testing.T) {
			publicationCrossCycle(t, c, fmt.Sprintf("cross_%02d", cycle), cycle == 1, false)
		})
	}
	t.Run("late-shared-authority", func(t *testing.T) { publicationCrossCycle(t, c, "late", false, true) })
	ctx := c.p.Ctx
	pool, _, _ := fixture.DatabaseScenarioPool(t, c.p, c.backend.PG, c.template, "")
	defer pool.Close()
	peer := publicationConn(t, ctx, pool)
	defer peer.Close()
	publicationState(t, ctx, peer, "O", "", "", 110)
}

func publicationCrossCycle(t *testing.T, c publicationCluster, prefix string, journal, late bool) {
	ctx := c.p.Ctx
	churn := "pub_" + c.backend.Name + "_" + prefix + "_churn"
	if late {
		c.create(t, churn, c.template)
	}
	var ops []func(context.Context) error
	var holders, journals []*sql.Tx
	var peers []*sql.Conn
	var waits []publicationProbe
	var names []string
	for i, suffix := range []string{"_a", "_b"} {
		name, pool := c.clone(t, prefix+suffix)
		names = append(names, name)
		peer := publicationConn(t, ctx, pool)
		peers = append(peers, peer)
		publicationSentinel(t, ctx, peer, 701+i)
		if late {
			publicationInstallLateGate(t, ctx, peer)
		}
		holder := publicationConn(t, ctx, pool)
		worker := publicationConn(t, ctx, pool)
		hp, wp := fixture.LockPID(t, ctx, holder), fixture.LockPID(t, ctx, worker)
		hold := publicationBegin(t, ctx, holder, nil)
		defer hold.Rollback()
		holders = append(holders, hold)
		if late {
			publicationExec(t, ctx, hold, "SELECT pg_advisory_xact_lock(17421,19081)")
			waits = append(waits, publicationAdvisoryWait(peer, wp, hp))
		} else {
			publicationExec(t, ctx, hold, "LOCK TABLE public.pub_lock_a IN SHARE ROW EXCLUSIVE MODE")
			waits = append(waits, publicationRelationWait(peer, wp, hp, publicationOID(t, ctx, peer, publicationLockA)))
		}
		var exec fixture.Executor = worker
		if journal || late {
			var opts *sql.TxOptions
			if late {
				// Keep the event trigger's statement snapshot stable while
				// the peer database publishes its shared setting.
				opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
			}
			tx := publicationBegin(t, ctx, worker, opts)
			defer tx.Rollback()
			journals = append(journals, tx)
			exec = tx
			if journal {
				publicationExec(t, ctx, tx, "ALTER TABLE public.pub_lock_b ENABLE ALWAYS TRIGGER pub_keep")
				publicationState(t, ctx, tx, "O", publicationLockB, "A", 701+i)
			}
		}
		ops = append(ops, publicationOperation(t, ctx, exec, publicationDisableDO, i == 0))
	}
	workers := publicationLaunch(ctx, ops...)
	defer workers.stop()
	workers.start(t)
	for i, wait := range waits {
		publicationWait(t, workers, i, names[i], wait)
		if late {
			publicationState(t, ctx, peers[i], "O", "", "", 701+i)
		}
	}
	if !late {
		c.create(t, churn, c.template)
	}
	var churnOID int64
	publicationOK(t, c.backend.DB.QueryRowContext(ctx, "SELECT oid::bigint FROM pg_database WHERE datname=$1", churn).Scan(&churnOID), "observe created "+churn)
	publicationExec(t, ctx, c.backend.DB, "ALTER DATABASE "+churn+" SET application_name='publication_churn'")
	var config string
	publicationOK(t, c.backend.DB.QueryRowContext(ctx, "SELECT setconfig::text FROM pg_db_role_setting WHERE setdatabase=$1::oid AND setrole=0", churnOID).Scan(&config), "observe settings for "+churn)
	if config != "{application_name=publication_churn}" {
		t.Fatalf("%s settings = %q", churn, config)
	}
	if !late {
		publicationDropChurn(t, ctx, c.backend.DB, churn, churnOID)
	}
	for i, holder := range holders {
		publicationOK(t, holder.Commit(), "release holder in "+names[i])
	}
	for i := range ops {
		publicationOK(t, workers.join(t, i), "DO in "+names[i])
	}
	const comment = "after peer database churn"
	for i, tx := range journals {
		if late {
			publicationState(t, ctx, tx, "D", "", "", 701+i)
			publicationState(t, ctx, peers[i], "O", "", "", 701+i)
			publicationOK(t, tx.Commit(), "commit late trigger changes in "+names[i])
			continue
		}
		publicationExec(t, ctx, tx, "COMMENT ON TABLE public.pub_lock_b IS '"+comment+"'")
		publicationOK(t, tx.Commit(), "commit journal in "+names[i])
		var got string
		publicationOK(t, peers[i].QueryRowContext(ctx, "SELECT obj_description('public.pub_lock_b'::regclass, 'pg_class')").Scan(&got), "observe committed comment in "+names[i])
		if got != comment {
			t.Fatalf("%s comment = %q, want %q", names[i], got, comment)
		}
	}
	for i, peer := range peers {
		publicationState(t, ctx, peer, "D", "", "", 701+i)
	}
	if late {
		publicationDropChurn(t, ctx, c.backend.DB, churn, churnOID)
	}
}

func publicationDropChurn(t *testing.T, ctx context.Context, admin *sql.DB, name string, oid int64) {
	t.Helper()
	publicationExec(t, ctx, admin, "DROP DATABASE "+name)
	const query = `SELECT NOT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)
		AND NOT EXISTS(SELECT 1 FROM pg_db_role_setting WHERE setdatabase=$2::oid)`
	publicationCheck(t, ctx, admin, query, name, oid)
}

func publicationInstallLateGate(t *testing.T, ctx context.Context, peer *sql.Conn) {
	t.Helper()
	publicationExec(t, ctx, peer, `CREATE FUNCTION public.pub_late_gate() RETURNS event_trigger LANGUAGE plpgsql AS $$
BEGIN
  IF (SELECT count(*) FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
      JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public'
      AND c.relname IN ('`+strings.Join(publicationTables, "','")+`')
      AND NOT t.tgisinternal AND t.tgenabled='D') = 27 THEN
    PERFORM pg_advisory_xact_lock(17421,19081);
  END IF;
END$$`)
	publicationExec(t, ctx, peer, "CREATE EVENT TRIGGER pub_late_gate ON ddl_command_end WHEN TAG IN ('ALTER TABLE') EXECUTE FUNCTION public.pub_late_gate()")
}

func publicationCancel(t *testing.T, c publicationCluster) {
	_, pool := c.clone(t, "cancel")
	_, otherPool := c.clone(t, "cancel_peer")
	ctx := c.p.Ctx
	other, peer, worker := publicationConn(t, ctx, otherPool), publicationConn(t, ctx, pool), publicationConn(t, ctx, pool)
	publicationSentinel(t, ctx, other, 801)
	pid := fixture.LockPID(t, ctx, worker)
	tables := []string{publicationLockA, publicationLockB}
	var holders []*sql.Tx
	var probes []publicationProbe
	var oids []int64
	for _, table := range tables {
		holder := publicationConn(t, ctx, pool)
		holderPID := fixture.LockPID(t, ctx, holder)
		tx := publicationBegin(t, ctx, holder, nil)
		defer tx.Rollback()
		publicationExec(t, ctx, tx, "LOCK TABLE public."+table+" IN SHARE ROW EXCLUSIVE MODE")
		oid := publicationOID(t, ctx, peer, table)
		oids = append(oids, oid)
		holders = append(holders, tx)
		probes = append(probes, publicationRelationWait(peer, pid, holderPID, oid))
	}
	tx := publicationBegin(t, ctx, worker, nil)
	defer tx.Rollback()
	workers := publicationLaunch(ctx, publicationOperation(t, ctx, tx, publicationDisableDO, false))
	defer workers.stop()
	workers.start(t)
	first := publicationWait(t, workers, 0, "first lock target", probes...)
	publicationOK(t, holders[first].Commit(), "release "+tables[first])
	second := 1 - first
	publicationWait(t, workers, 0, "second lock target "+tables[second], probes[second])
	publicationCheck(t, ctx, peer, "SELECT EXISTS(SELECT 1 FROM pg_locks WHERE "+publicationRelationLock+" AND granted)", pid, oids[first])
	publicationState(t, ctx, peer, "O", "", "", 110)
	publicationState(t, ctx, other, "O", "", "", 801)
	publicationCheck(t, ctx, peer, "SELECT pg_cancel_backend($1)", pid)
	publicationError(t, workers.join(t, 0), fixture.Diagnostic{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014", Message: "canceling statement due to user request",
		Context: fmt.Sprintf("SQL statement \"ALTER TABLE public.%s DISABLE TRIGGER ALL\"\nPL/pgSQL function inline_code_block line 11 at EXECUTE", tables[second]),
	})
	publicationState(t, ctx, peer, "O", "", "", 110)
	publicationState(t, ctx, other, "O", "", "", 801)
	publicationOK(t, tx.Rollback(), "rollback canceled DO")
	publicationState(t, ctx, worker, "O", "", "", 110)
	publicationState(t, ctx, peer, "O", "", "", 110)
	publicationState(t, ctx, other, "O", "", "", 801)
}

func publicationVisibility(t *testing.T, c publicationCluster) {
	_, pool := c.clone(t, "visibility")
	_, otherPool := c.clone(t, "visibility_peer")
	ctx := c.p.Ctx
	other, peer, writer := publicationConn(t, ctx, otherPool), publicationConn(t, ctx, pool), publicationConn(t, ctx, pool)
	publicationSentinel(t, ctx, other, 901)
	reader := publicationBegin(t, ctx, peer, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	defer reader.Rollback()
	publicationState(t, ctx, reader, "O", "", "", 110)
	tx := publicationBegin(t, ctx, writer, nil)
	defer tx.Rollback()
	publicationExec(t, ctx, tx, publicationDisableDO)
	publicationState(t, ctx, tx, "D", "", "", 110)
	publicationState(t, ctx, reader, "O", "", "", 110)
	publicationState(t, ctx, other, "O", "", "", 901)
	publicationOK(t, tx.Commit(), "commit trigger modes")
	publicationState(t, ctx, reader, "D", "", "", 110)
	publicationState(t, ctx, other, "O", "", "", 901)
	publicationOK(t, reader.Commit(), "close observation transaction")
	publicationAuditWrite(t, ctx, peer, []int{1})
	publicationAuditWrite(t, ctx, other, []int{1, 11, 12, 13, 14})
}

func publicationConflict(t *testing.T, c publicationCluster) {
	_, pool := c.clone(t, "conflict")
	ctx := c.p.Ctx
	peer, holder, worker := publicationConn(t, ctx, pool), publicationConn(t, ctx, pool), publicationConn(t, ctx, pool)
	hp, wp := fixture.LockPID(t, ctx, holder), fixture.LockPID(t, ctx, worker)
	const disable = "ALTER TABLE public.pub_lock_b DISABLE TRIGGER ALL"
	hold := publicationBegin(t, ctx, holder, nil)
	defer hold.Rollback()
	publicationExec(t, ctx, hold, "ALTER TABLE public.pub_lock_b ENABLE ALWAYS TRIGGER pub_keep")
	loser := publicationBegin(t, ctx, worker, nil)
	defer loser.Rollback()
	publicationExec(t, ctx, loser, "SET LOCAL lock_timeout='100ms'")
	timeout, cancel := context.WithTimeout(ctx, fixture.Liveness)
	defer cancel()
	_, err := loser.ExecContext(timeout, disable)
	publicationError(t, err, fixture.Diagnostic{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "55P03", Message: "canceling statement due to lock timeout",
	})
	publicationState(t, ctx, peer, "O", "", "", 110)
	publicationOK(t, loser.Rollback(), "rollback timed-out trigger change")
	publicationOK(t, hold.Commit(), "commit winning trigger change")
	publicationState(t, ctx, peer, "O", publicationLockB, "A", 110)

	hold = publicationBegin(t, ctx, holder, nil)
	defer hold.Rollback()
	publicationExec(t, ctx, hold, "LOCK TABLE public.pub_lock_b IN SHARE ROW EXCLUSIVE MODE")
	workers := publicationLaunch(ctx, publicationOperation(t, ctx, worker, disable, true))
	defer workers.stop()
	workers.start(t)
	publicationWait(t, workers, 0, "contended "+publicationLockB, publicationRelationWait(peer, wp, hp, publicationOID(t, ctx, peer, publicationLockB)))
	publicationOK(t, hold.Commit(), "release lock for fresh trigger change")
	publicationOK(t, workers.join(t, 0), "fresh trigger change after release")
	publicationState(t, ctx, peer, "O", publicationLockB, "D", 110)
}

func publicationState(t *testing.T, ctx context.Context, x fixture.Executor, mode, overrideTable, overrideMode string, sentinel int) {
	t.Helper()
	const tables = "SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND c.relkind='r' ORDER BY c.relname"
	publicationRows(t, ctx, x, tables, publicationTables)
	const user = `SELECT c.relname||':'||t.tgname||':'||t.tgenabled::text FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
		JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND NOT t.tgisinternal ORDER BY c.relname,t.tgname`
	var wantUser, wantFK, wantRI, wantSeed, seedQueries []string
	for i, table := range publicationTables {
		wantMode, value := mode, 100+i
		if table == overrideTable {
			wantMode = overrideMode
		}
		if table == publicationLockA {
			value = sentinel
			for _, name := range []string{"pub_after_row", "pub_after_stmt", "pub_before_row"} {
				wantUser = append(wantUser, table+":"+name+":"+wantMode)
			}
		}
		wantUser = append(wantUser, table+":"+publicationKeep+":"+wantMode)
		wantSeed = append(wantSeed, fmt.Sprintf("%s:1:%d", table, value))
		seedQueries = append(seedQueries, "SELECT '"+table+":'||id::text||':'||v::text AS seed FROM public."+table)
	}
	publicationRows(t, ctx, x, user, wantUser)
	const fk = `SELECT f.conname||':'||child.relname||':'||parent.relname FROM pg_constraint f
		JOIN pg_class child ON child.oid=f.conrelid JOIN pg_class parent ON parent.oid=f.confrelid
		JOIN pg_namespace n ON n.oid=f.connamespace WHERE n.nspname='public' AND f.contype='f' ORDER BY f.conname`
	const ri = `SELECT f.conname||':'||owner.relname||':'||opposite.relname||':'||t.tgenabled::text FROM pg_trigger t
		JOIN pg_constraint f ON f.oid=t.tgconstraint JOIN pg_class owner ON owner.oid=t.tgrelid
		JOIN pg_class opposite ON opposite.oid=t.tgconstrrelid JOIN pg_namespace n ON n.oid=f.connamespace
		WHERE n.nspname='public' AND f.contype='f' AND t.tgisinternal ORDER BY f.conname,owner.relname,opposite.relname,t.tgenabled`
	for _, fk := range publicationFKs {
		wantFK = append(wantFK, fk.name+":"+fk.child+":"+fk.parent)
		parent, child := fk.name+":"+fk.parent+":"+fk.child+":"+mode, fk.name+":"+fk.child+":"+fk.parent+":"+mode
		wantRI = append(wantRI, parent, parent, child, child)
	}
	publicationRows(t, ctx, x, fk, wantFK)
	publicationRows(t, ctx, x, ri, wantRI)
	publicationRows(t, ctx, x, strings.Join(seedQueries, " UNION ALL ")+" ORDER BY seed", wantSeed)
}

func publicationAuditWrite(t *testing.T, ctx context.Context, c *sql.Conn, want []int) {
	t.Helper()
	tx := publicationBegin(t, ctx, c, nil)
	defer tx.Rollback()
	publicationExec(t, ctx, tx, "INSERT INTO public.pub_lock_a VALUES (2,222)")
	golden := make([]string, len(want))
	for i, id := range want {
		value := 42
		if id == 1 {
			value = 100
		}
		golden[i] = fmt.Sprintf("%d:%d", id, value)
	}
	publicationRows(t, ctx, tx, "SELECT id::text||':'||v::text FROM public.pub_audit ORDER BY id", golden)
	publicationOK(t, tx.Rollback(), "rollback audit probe")
}

func publicationSentinel(t *testing.T, ctx context.Context, c *sql.Conn, value int) {
	t.Helper()
	publicationExec(t, ctx, c, fmt.Sprintf("UPDATE public.pub_lock_a SET v=%d WHERE id=1", value))
}

func publicationRows(t *testing.T, ctx context.Context, x fixture.Executor, q string, want []string) {
	t.Helper()
	r, err := x.QueryContext(ctx, q)
	publicationOK(t, err, q)
	defer r.Close()
	var got []string
	for r.Next() {
		var value string
		publicationOK(t, r.Scan(&value), q)
		got = append(got, value)
	}
	publicationOK(t, r.Err(), q)
	if !slices.Equal(got, want) {
		t.Fatalf("%s\ngot  %v\nwant %v", q, got, want)
	}
}

func publicationConn(t *testing.T, ctx context.Context, db *sql.DB) *sql.Conn {
	t.Helper()
	conn, err := db.Conn(ctx)
	publicationOK(t, err, "pin connection")
	t.Cleanup(func() { conn.Close() })
	return conn
}

func publicationBegin(t *testing.T, ctx context.Context, conn *sql.Conn, opts *sql.TxOptions) *sql.Tx {
	t.Helper()
	tx, err := conn.BeginTx(ctx, opts)
	publicationOK(t, err, "begin transaction")
	return tx
}

func publicationExec(t *testing.T, ctx context.Context, x fixture.Executor, q string) {
	t.Helper()
	_, err := x.ExecContext(ctx, q)
	publicationOK(t, err, q)
}

func publicationCheck(t *testing.T, ctx context.Context, x interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, q string, args ...any) {
	t.Helper()
	var got bool
	publicationOK(t, x.QueryRowContext(ctx, q, args...).Scan(&got), q)
	if !got {
		t.Fatalf("predicate false: %s (%v)", q, args)
	}
}

func publicationRawConflict(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "catalog publication conflict") || strings.Contains(message, "catalog replaced before publication")
}

func publicationOK(t *testing.T, err error, step string) {
	t.Helper()
	if err != nil {
		if publicationRawConflict(err) {
			t.Fatalf("%s: ordinary concurrency leaked an internal catalog failure: %v", step, err)
		}
		t.Fatalf("%s: %v", step, err)
	}
}

func publicationError(t *testing.T, err error, want fixture.Diagnostic) {
	t.Helper()
	if publicationRawConflict(err) {
		t.Fatalf("ordinary concurrency leaked an internal catalog failure: %v", err)
	}
	fixture.AssertDiagnostic(t, err, &want)
}

func publicationOperation(t *testing.T, ctx context.Context, x fixture.Executor, q string, prepare bool) func(context.Context) error {
	t.Helper()
	if !prepare {
		return func(ctx context.Context) error { _, err := x.ExecContext(ctx, q); return err }
	}
	s, err := x.PrepareContext(ctx, q)
	publicationOK(t, err, "prepare "+q)
	t.Cleanup(func() { s.Close() })
	return func(ctx context.Context) error { _, err := s.ExecContext(ctx); return err }
}

type publicationWorker struct {
	ready, done chan struct{}
	err         error // read only after done closes
}

type publicationWorkers struct {
	ctx     context.Context
	cancel  context.CancelFunc
	release chan struct{}
	workers []publicationWorker
}

func publicationLaunch(parent context.Context, ops ...func(context.Context) error) *publicationWorkers {
	ctx, cancel := context.WithTimeout(parent, fixture.Liveness)
	g := &publicationWorkers{ctx, cancel, make(chan struct{}), make([]publicationWorker, len(ops))}
	for i, op := range ops {
		w := &g.workers[i]
		w.ready, w.done = make(chan struct{}), make(chan struct{})
		go func() {
			defer close(w.done)
			close(w.ready)
			select {
			case <-g.release:
				w.err = op(ctx)
			case <-ctx.Done():
				w.err = ctx.Err()
			}
		}()
	}
	return g
}

func (g *publicationWorkers) start(t *testing.T) {
	t.Helper()
	for i := range g.workers {
		select {
		case <-g.workers[i].ready:
		case <-g.ctx.Done():
			t.Fatalf("worker %d not ready: %v", i+1, g.ctx.Err())
		}
	}
	close(g.release)
}

func (g *publicationWorkers) join(t *testing.T, i int) error {
	t.Helper()
	select {
	case <-g.workers[i].done:
		return g.workers[i].err
	case <-g.ctx.Done():
		t.Fatalf("worker %d did not finish: %v", i+1, g.ctx.Err())
		return nil
	}
}

func (g *publicationWorkers) stop() {
	g.cancel()
	for i := range g.workers {
		<-g.workers[i].done
	}
}

type publicationProbe struct {
	observer *sql.Conn
	query    string
	args     []any
}

const publicationRelationLock = `pid=$1 AND relation=$2::oid AND locktype='relation' AND mode='ShareRowExclusiveLock'
	AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`

func publicationOID(t *testing.T, ctx context.Context, peer *sql.Conn, table string) int64 {
	t.Helper()
	var oid int64
	publicationOK(t, peer.QueryRowContext(ctx, "SELECT $1::regclass::oid::bigint", "public."+table).Scan(&oid), "resolve "+table)
	return oid
}

func publicationRelationWait(peer *sql.Conn, worker, holder int, oid int64) publicationProbe {
	return publicationProbe{peer, "SELECT EXISTS(SELECT 1 FROM pg_locks WHERE " + publicationRelationLock + " AND NOT granted) AND $3=ANY(pg_blocking_pids($1))", []any{worker, oid, holder}}
}

func publicationAdvisoryWait(peer *sql.Conn, worker, holder int) publicationProbe {
	const address = `locktype='advisory' AND mode='ExclusiveLock' AND classid::bigint=17421 AND objid::bigint=19081 AND objsubid=2
		AND database=(SELECT oid FROM pg_database WHERE datname=current_database())`
	return publicationProbe{peer, "SELECT EXISTS(SELECT 1 FROM pg_locks WHERE " + address + " AND pid=$1 AND NOT granted) AND " +
		"EXISTS(SELECT 1 FROM pg_locks WHERE " + address + " AND pid=$2 AND granted) AND $2=ANY(pg_blocking_pids($1))", []any{worker, holder}}
}

func publicationWait(t *testing.T, g *publicationWorkers, i int, label string, probes ...publicationProbe) int {
	t.Helper()
	w := &g.workers[i]
	for {
		select {
		case <-w.done:
			publicationOK(t, w.err, "waiting for "+label)
			t.Fatalf("%s: operation finished without its expected lock wait", label)
		default:
		}
		for j, probe := range probes {
			var ready bool
			publicationOK(t, probe.observer.QueryRowContext(g.ctx, probe.query, probe.args...).Scan(&ready), "observe wait: "+label)
			if ready {
				return j
			}
		}
		runtime.Gosched()
	}
}
