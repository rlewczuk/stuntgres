package reference_test

import (
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceDblinkQueryRule(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		e.grantRead()
		e.run(fixture.Exec("GRANT UPDATE ON public.dbq_rows TO "+dblinkQueryReader, 0))
		const name = "dbq_rule_link"
		pid := e.open(name)

		s.exec("CREATE TABLE dbc_ext.dbq_rule_event(id integer PRIMARY KEY, requested integer)")
		s.exec("CREATE TABLE dbc_ext.dbq_rule_result(id integer PRIMARY KEY, payload text)")
		s.run(fixture.Exec("INSERT INTO dbc_ext.dbq_rule_event VALUES (2,0)", 1))
		s.run(fixture.Exec("INSERT INTO dbc_ext.dbq_rule_result VALUES (2,'local sentinel')", 1))
		s.exec(`CREATE RULE dbq_rule AS ON UPDATE TO dbc_ext.dbq_rule_event DO ALSO
			UPDATE dbc_ext.dbq_rule_result SET payload=r.value
			FROM ROWS FROM (dbc_ext.dblink('` + name + `'::text,$$
				UPDATE public.dbq_rows SET payload=payload||'!' WHERE id='2' RETURNING id,payload
			$$::text) AS (remote_id integer,remote_value varchar(24))) AS r(k,value)
			WHERE dbq_rule_result.id=r.k AND r.k=OLD.id`)

		dependency := fixture.Select(`SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid
			WHERE d.classid='pg_rewrite'::regclass AND d.refclassid='pg_proc'::regclass AND d.deptype='n'
			AND rw.ev_class='dbc_ext.dbq_rule_event'::regclass AND rw.rulename='dbq_rule'
			AND d.refobjid='dbc_ext.dblink(text,text)'::regprocedure::oid`,
			[]string{"n"}, []string{"INT8"}, [][]any{{int64(1)}})
		checkEndpoint := func(want string) {
			e.run(fixture.Select("SELECT payload FROM public.dbq_rows WHERE id='2'",
				[]string{"payload"}, []string{"TEXT"}, [][]any{{want}}))
		}
		fire := func(want string) {
			s.run(fixture.Exec("UPDATE dbc_ext.dbq_rule_event SET requested=requested+1 WHERE id=2", 1))
			s.run(fixture.Select("SELECT id,payload FROM dbc_ext.dbq_rule_result",
				[]string{"id", "payload"}, []string{"INT4", "TEXT"}, [][]any{{int64(2), want}}))
			checkEndpoint(want)
		}
		s.run(dependency)
		checkEndpoint("endpoint α")
		fire("endpoint α!")

		if !s.b.PG {
			dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
			if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
				s.t.Fatal("restore typed dblink mutation rule", err)
			}
			s.assertClosed(pid)
			s.list()
			s.run(dependency)
			checkEndpoint("endpoint α!")
			pid = e.open(name)
			fire("endpoint α!!")
		}
		s.disconnect(new(name), pid)
	})
}
