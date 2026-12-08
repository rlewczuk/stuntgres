package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationPhysicalInventory(t *testing.T) {
	for _, tc := range []struct {
		name, setup, typ, value string
	}{
		{"enum", "CREATE TYPE nte_enum AS ENUM('é')", "nte_enum", "'é'::nte_enum"},
		{"domain", "CREATE DOMAIN nte_domain AS integer CHECK(VALUE>0)", "nte_domain", "'1'::nte_domain"},
		{"composite", "CREATE TYPE nte_pair AS(a integer,b text)", "nte_pair", "'(1,é)'::nte_pair"},
		{"multirange", "", "int4multirange", "'{[1,2)}'::int4multirange"},
		{"interval", "", "interval", "INTERVAL '1 day'"},
		{"timetz", "", "timetz", "TIMETZ '00:00:00+00'"},
		{"name", "", "name", "'é'::name"},
		{"bpchar", "", "char(3)", "'é'::char(3)"},
		{"varchar", "", "varchar(3)", "'é'::varchar(3)"},
		{"uuid", "", "uuid", "'00000000-0000-0000-0000-000000000001'::uuid"},
		{"inet", "", "inet", "'127.0.0.1'::inet"},
		{"macaddr", "", "macaddr", "'00:00:00:00:00:01'::macaddr"},
		{"jsonb", "", "jsonb", "'{\"é\":1}'::jsonb"},
		{"jsonpath", "", "jsonpath", "'$.x'::jsonpath"},
		{"text_array", "", "text[]", "'{é,NULL}'::text[]"},
		{"enum_array", "CREATE TYPE nte_enum AS ENUM('é')", "integer", "width_bucket('é'::nte_enum,'{é}'::nte_enum[])"},
		{"domain_array", "CREATE DOMAIN nte_domain AS integer CHECK(VALUE>0)", "nte_domain[]", "'{1}'::nte_domain[]"},
		{"composite_array", "CREATE TYPE nte_pair AS(a integer,b text)", "nte_pair[]", "ARRAY['(1,é)'::nte_pair]"},
		{"int2vector", "", "int2vector", "'1 2 3'::int2vector"},
		{"oidvector", "", "oidvector", "'1 2 3'::oidvector"},
		{"int2vector_empty", "", "int2vector", "''::int2vector"},
		{"oidvector_empty", "", "oidvector", "''::oidvector"},
		{"int2vector_edges", "", "int2vector", "'-32768 32767'::int2vector"},
		{"oidvector_edges", "", "oidvector", "'0 4294967295'::oidvector"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					if tc.setup != "" {
						nodeTreeExec(t, p, b, tc.setup)
					}
					nodeTreeExec(t, p, b, "CREATE TABLE nte_physical(v "+tc.typ+" DEFAULT "+tc.value+")")
					fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_physical'::regclass", ntePhysicalPayload(t, p, b, tc.name), nil, "")
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT count(*) AS n FROM nte_physical", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				})
			}
		})
	}
}

func TestReferenceNodeTreeExactRepresentationProviderInventory(t *testing.T) {
	for _, tc := range []struct {
		name, extension, expression string
	}{
		{"cube", "cube", "cube(ARRAY[1.0,2.0]::float8[])"},
		{"cube_spatial", "cube", "cube_distance('(1)'::cube,'(2)'::cube)"},
		{"earth", "cube,earthdistance", "ll_to_earth(0::float8,0::float8)"},
		{"soundex", "fuzzystrmatch", "soundex('é')"},
		{"metaphone", "fuzzystrmatch", "metaphone('hello',4)"},
		{"dmetaphone", "fuzzystrmatch", "dmetaphone('hello')"},
		{"levenshtein", "fuzzystrmatch", "levenshtein('é','e')"},
		{"uuid", "uuid-ossp", "uuid_generate_v5(uuid_ns_dns(),'example')"},
		{"digest", "pgcrypto", "digest('é','sha256')"},
		{"hmac", "pgcrypto", "hmac('é','key','sha256')"},
		{"citext", "citext", "'é'::citext"},
		{"hstore", "hstore", "'é=>x'::hstore"},
		{"ltree", "ltree", "'a.b'::ltree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					var extensions []string
					if tc.extension == "cube,earthdistance" {
						extensions = []string{"cube", "earthdistance"}
					} else {
						extensions = []string{tc.extension}
					}
					defer func() {
						for i := len(extensions) - 1; i >= 0; i-- {
							if _, err := b.DB.ExecContext(p.Ctx, "DROP EXTENSION IF EXISTS "+pgProcIdent(extensions[i])+" CASCADE"); err != nil {
								t.Error(err)
							}
						}
					}()
					for _, extension := range extensions {
						nodeTreeExec(t, p, b, "CREATE EXTENSION "+pgProcIdent(extension))
					}
					nodeTreeExec(t, p, b, "CREATE VIEW nte_provider AS SELECT "+tc.expression+" AS v")
					fixture.NodeTreeRoutes(t, p, b, "SELECT ev_action FROM pg_rewrite WHERE ev_class='nte_provider'::regclass AND rulename='_RETURN'", nteProviderPayload(t, p, b, tc.name), nil, "")
				})
			}
		})
	}
}
