package reference_test

import (
	"runtime"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceCatalogPublicationEnumACLOverlap(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pub_enum_acl_reader"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			ctx := p.Ctx
			peer := publicationConn(t, ctx, b.DB)
			editType := publicationConn(t, ctx, b.DB)
			editTrigger := publicationConn(t, ctx, b.DB)
			grantUsage := publicationConn(t, ctx, b.DB)
			for _, q := range []string{
				"CREATE ROLE pub_enum_acl_reader",
				"CREATE TYPE public.pub_enum_acl_state AS ENUM ('ready', 'done')",
				"REVOKE USAGE ON TYPE public.pub_enum_acl_state FROM PUBLIC",
				"CREATE TABLE public.pub_enum_acl_job (state text)",
				"CREATE TABLE public.pub_enum_acl_audit (state text)",
				`CREATE FUNCTION public.pub_enum_acl_log() RETURNS trigger LANGUAGE plpgsql AS $$
				 BEGIN INSERT INTO public.pub_enum_acl_audit VALUES (NEW.state); RETURN NEW; END $$`,
				`CREATE TRIGGER predicate AFTER INSERT ON public.pub_enum_acl_job FOR EACH ROW
				 WHEN (NEW.state::public.pub_enum_acl_state = 'ready'::public.pub_enum_acl_state)
				 EXECUTE FUNCTION public.pub_enum_acl_log()`,
			} {
				publicationExec(t, ctx, peer, q)
			}
			const triggerMode = `SELECT tgenabled::text FROM pg_trigger
				WHERE tgrelid='public.pub_enum_acl_job'::regclass AND tgname='predicate'`
			const usage = `SELECT has_type_privilege('pub_enum_acl_reader','public.pub_enum_acl_state','USAGE') = $1::boolean`
			publicationCheck(t, ctx, peer, usage, false)
			job := publicationOID(t, ctx, peer, "pub_enum_acl_job")
			enumPID, triggerPID, grantPID := fixture.LockPID(t, ctx, editType), fixture.LockPID(t, ctx, editTrigger), fixture.LockPID(t, ctx, grantUsage)
			tx := publicationBegin(t, ctx, editTrigger, nil)
			defer tx.Rollback()
			publicationExec(t, ctx, tx, "ALTER TABLE public.pub_enum_acl_job DISABLE TRIGGER predicate")
			publicationRows(t, ctx, tx, triggerMode, []string{"D"})
			publicationRows(t, ctx, peer, triggerMode, []string{"O"})

			enum := publicationLaunch(ctx, publicationOperation(t, ctx, editType,
				"ALTER TYPE public.pub_enum_acl_state ADD VALUE 'queued' AFTER 'done'", false))
			defer enum.stop()
			enum.start(t)
			const blockedBy = "$2=ANY(pg_blocking_pids($1))"
			enumProbe := publicationProbe{peer, "SELECT " + blockedBy + ` AND EXISTS (
				SELECT 1 FROM pg_locks WHERE pid=$1 AND relation=$3::oid AND locktype='relation' AND NOT granted
				AND database=(SELECT oid FROM pg_database WHERE datname=current_database()))`, []any{enumPID, triggerPID, job}}
			enumWaiting := publicationWaitOrDone(t, enum, "add enum label", enumProbe)

			grant := publicationLaunch(ctx, publicationOperation(t, ctx, grantUsage,
				"GRANT USAGE ON TYPE public.pub_enum_acl_state TO pub_enum_acl_reader", false))
			defer grant.stop()
			grant.start(t)
			// The ACL may serialize behind the enum writer. Otherwise prove it
			// committed while the trigger transaction still holds its lock.
			grantWaiting := publicationWaitOrDone(t, grant, "grant enum usage",
				publicationProbe{peer, "SELECT " + blockedBy, []any{grantPID, enumPID}})
			publicationCheck(t, grant.ctx, peer, usage, !grantWaiting)
			if enumWaiting {
				publicationCheck(t, enum.ctx, peer, enumProbe.query, enumProbe.args...)
			}
			publicationOK(t, tx.Commit(), "commit trigger mode")
			publicationOK(t, enum.join(t, 0), "publish enum label")
			publicationOK(t, grant.join(t, 0), "publish enum usage grant")

			publicationCheck(t, ctx, peer, usage, true)
			publicationRows(t, ctx, peer, `SELECT enumlabel::text FROM pg_enum
				WHERE enumtypid='public.pub_enum_acl_state'::regtype::oid ORDER BY enumsortorder`, []string{"ready", "done", "queued"})
			publicationRows(t, ctx, peer, triggerMode, []string{"D"})
			fixture.LockExec(t, ctx, peer, "INSERT INTO public.pub_enum_acl_job VALUES ('ready')", 1)
			publicationRows(t, ctx, peer, "SELECT state FROM public.pub_enum_acl_audit", nil)
			publicationExec(t, ctx, peer, "ALTER TABLE public.pub_enum_acl_job ENABLE TRIGGER predicate")
			fixture.LockExec(t, ctx, peer, "INSERT INTO public.pub_enum_acl_job VALUES ('queued'), ('ready')", 2)
			publicationRows(t, ctx, peer, "SELECT state FROM public.pub_enum_acl_audit", []string{"ready"})
		})
	}
}

// publicationWaitOrDone returns true for an observed lock wait and false for successful completion.
func publicationWaitOrDone(t *testing.T, g *publicationWorkers, step string, probe publicationProbe) bool {
	t.Helper()
	w := &g.workers[0]
	for {
		select {
		case <-w.done:
			publicationOK(t, w.err, step)
			return false
		default:
		}
		var blocked bool
		publicationOK(t, probe.observer.QueryRowContext(g.ctx, probe.query, probe.args...).Scan(&blocked), "observe wait or completion: "+step)
		if blocked {
			return true
		}
		runtime.Gosched()
	}
}
