package reference_test

import (
	"fmt"
	"testing"
)

// A reg* cast that runs inside a referential action needs the rights of the
// referencing table's owner, also in a default, a trigger WHEN and a domain
// CHECK, and after the statement has resolved casts of its own. Nothing of what
// the owner may not see is stored.
func TestReferenceForeignActionsCastRights(t *testing.T) {
	actionSessions(t, []string{"at_own"}, func(a *actionSession) {
		a.exec("CREATE ROLE at_own", "GRANT ALL ON SCHEMA public TO at_own", "CREATE SCHEMA at_secret",
			"CREATE TABLE at_secret.t(a integer)", "CREATE TYPE at_secret.ty AS (a integer)",
			"CREATE TABLE public.at_top(k text PRIMARY KEY)", "GRANT ALL ON public.at_top TO at_own",
			"INSERT INTO public.at_top VALUES ('default'), ('when'), ('domain'), ('at_secret.t'), ('none')",
			"SET ROLE at_own",
			"CREATE TABLE public.at_default(n text, k text DEFAULT lower('AT_SECRET.T')::regclass::text REFERENCES public.at_top ON DELETE SET DEFAULT)",
			"CREATE TABLE public.at_when(n text, k text REFERENCES public.at_top ON DELETE SET NULL)",
			"CREATE FUNCTION public.at_keep() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
			`CREATE TRIGGER t BEFORE UPDATE ON public.at_when FOR EACH ROW WHEN (lower('AT_SECRET.T')::regclass::text IS NOT NULL)
				EXECUTE FUNCTION public.at_keep()`,
			"CREATE DOMAIN public.at_d AS text", "CREATE TABLE public.at_domain(n text, k public.at_d REFERENCES public.at_top ON DELETE SET NULL)",
			"RESET ROLE", "INSERT INTO public.at_default VALUES ('default', 'default')", "INSERT INTO public.at_when VALUES ('when', 'when')",
			"INSERT INTO public.at_domain VALUES ('domain', 'domain')", "SET ROLE at_own",
			"ALTER DOMAIN public.at_d ADD CHECK (lower('AT_SECRET.TY')::regtype::text IS NOT NULL) NOT VALID", "RESET ROLE")
		for _, key := range []string{"default", "when", "domain"} {
			for _, cast := range []string{"", " AND lower('AT_TOP')::regclass IS NOT NULL"} {
				statement := "DELETE FROM public.at_top WHERE k='" + key + "'" + cast
				refused := func(q string) {
					a.t.Helper()
					a.refused(q, "42501", "permission denied for schema at_secret")
				}
				kept := func() {
					a.t.Helper()
					a.is(key+" 1", fmt.Sprintf(`SELECT concat_ws(' ', (SELECT k FROM public.at_%s),
						(SELECT count(*) FROM public.at_top WHERE k='%s'))`, key, key))
				}
				refused(statement)
				kept()
				refused("DO $$BEGIN " + statement + "; END$$")
				kept()
				for _, isolation := range []string{"REPEATABLE READ", "SERIALIZABLE"} {
					a.exec("BEGIN ISOLATION LEVEL " + isolation)
					refused(statement)
					a.exec("ROLLBACK")
					kept()
				}
				if err := a.prepared(statement); err == nil {
					a.t.Errorf("prepared %s succeeded", statement)
				}
				kept()
			}
		}
		a.exec("DROP TABLE public.at_default, public.at_when, public.at_domain, public.at_top", "DROP DOMAIN public.at_d",
			"DROP SCHEMA at_secret CASCADE")
	})
}
