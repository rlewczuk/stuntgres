package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceLtreeArrayGiSTOptions(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }

		run(fixture.Exec("CREATE EXTENSION ltree", 0))
		run(fixture.Exec("CREATE TABLE la_opts(id integer, v ltree[], tv tsvector)", 0))
		run(fixture.Exec("INSERT INTO la_opts VALUES (1, '{Top.Z}', 'a:1'), (2, NULL, NULL)", 2))

		indexes := []struct {
			name, spec, def string
			attopts         any
			prepared        bool
		}{
			{"la_def", "(v)", "CREATE INDEX la_def ON public.la_opts USING gist (v)", nil, false},
			{"la_exp", "(v gist__ltree_ops)", "CREATE INDEX la_exp ON public.la_opts USING gist (v)", nil, true},
			{"la_min", "(v gist__ltree_ops(siglen=1))", "CREATE INDEX la_min ON public.la_opts USING gist (v gist__ltree_ops (siglen='1'))", "{siglen=1}", false},
			{"la_odd", "(v gist__ltree_ops(siglen=3))", "CREATE INDEX la_odd ON public.la_opts USING gist (v gist__ltree_ops (siglen='3'))", "{siglen=3}", true},
			{"la_28", "(v gist__ltree_ops(siglen=28))", "CREATE INDEX la_28 ON public.la_opts USING gist (v gist__ltree_ops (siglen='28'))", "{siglen=28}", false},
			{"la_max", "(v gist__ltree_ops(siglen=2024))", "CREATE INDEX la_max ON public.la_opts USING gist (v gist__ltree_ops (siglen='2024'))", "{siglen=2024}", true},
			{"la_lex", "(v gist__ltree_ops(siglen='003'))", "CREATE INDEX la_lex ON public.la_opts USING gist (v gist__ltree_ops (siglen='003'))", "{siglen=003}", false},
			{"la_tv", "(tv tsvector_ops(siglen=124))", "CREATE INDEX la_tv ON public.la_opts USING gist (tv tsvector_ops (siglen='124'))", "{siglen=124}", true},
		}
		for _, tc := range indexes {
			step := fixture.Exec("CREATE INDEX "+tc.name+" ON la_opts USING gist "+tc.spec, 0)
			if tc.prepared {
				step = fixture.Prepared(step)
			}
			run(step)
		}

		both(fixture.Select(`SELECT c.relname,a.attoptions::text AS options
FROM pg_class c JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum=1
WHERE c.relname IN ('la_def','la_exp','la_min','la_odd','la_28','la_max','la_lex','la_tv')
ORDER BY c.relname`,
			[]string{"relname", "options"}, []string{"NAME", "TEXT"},
			[][]any{
				{"la_28", "{siglen=28}"},
				{"la_def", nil},
				{"la_exp", nil},
				{"la_lex", "{siglen=003}"},
				{"la_max", "{siglen=2024}"},
				{"la_min", "{siglen=1}"},
				{"la_odd", "{siglen=3}"},
				{"la_tv", "{siglen=124}"},
			}))

		for _, tc := range indexes {
			ordinal := "v"
			if tc.name == "la_tv" {
				ordinal = "tv"
			}
			both(fixture.Select(
				"SELECT pg_get_indexdef('public."+tc.name+"'::regclass) AS def, pg_get_indexdef('public."+tc.name+"'::regclass, 1, false) AS ord",
				[]string{"def", "ord"}, []string{"TEXT", "TEXT"},
				[][]any{{tc.def, ordinal}}))
		}

		// When public is not on search_path, explicit opclass with options is schema-qualified,
		// while default no-options index still omits the opclass.
		run(fixture.Exec("SET search_path TO pg_catalog", 0))
		both(fixture.Select(
			"SELECT pg_get_indexdef('public.la_def'::regclass) AS def_plain, pg_get_indexdef('public.la_max'::regclass) AS def_max",
			[]string{"def_plain", "def_max"}, []string{"TEXT", "TEXT"},
			[][]any{{
				"CREATE INDEX la_def ON public.la_opts USING gist (v)",
				"CREATE INDEX la_max ON public.la_opts USING gist (v public.gist__ltree_ops (siglen='2024'))",
			}}))
		run(fixture.Exec("RESET search_path", 0))
	})
}
