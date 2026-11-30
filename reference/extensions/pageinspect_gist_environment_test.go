package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePageinspectGISTPresentation(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"SET quote_all_identifiers TO off", "CREATE TABLE gist_quoted(\"P Key\" point)", "CREATE INDEX gist_quoted_idx ON gist_quoted USING gist(\"P Key\")", "CREATE INDEX gist_expression_idx ON gist_data USING gist ((p + p))"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		gistTyped(t, p, b, c, gistImage(1, gistPointTuple()), "gist_quoted_idx", `("P Key")=("(4,5),(1,2)")`)
		// ruleutils get_indexdef wraps a non-function OpExpr once; gistfuncs adds
		// the surrounding column-list parentheses. Oracle checkpoint confirms this
		// independently derived pretty-presentation expectation.
		gistTyped(t, p, b, c, gistImage(1, gistPointTuple()), "gist_expression_idx", `((p + p))=("(4,5),(1,2)")`)
	})
}
func TestReferencePageinspectGISTEnvironment(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"CREATE TABLE gist_environment(p point,d date,z timestamptz,b bytea,f float8)", "CREATE INDEX gist_environment_idx ON gist_environment USING gist(p) INCLUDE(d,z,b,f)"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		data := gistAppend(gistBox(), brinLE32(0), 4, false)
		data = gistAppend(data, brinLE64(0), 8, false)
		data = gistAppend(data, brinShort([]byte{0, 255, 92}), 4, true)
		data = gistAppend(data, brinLE64(0x3ff3c0ca428c59fb), 8, false)
		page := gistImage(1, gistTuple(data, nil))
		q := gistQuery(2)
		st, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		cases := []struct {
			settings []string
			want     string
		}{
			{[]string{"SET datestyle TO 'ISO, MDY'", "SET TIME ZONE 'UTC'", "SET bytea_output TO 'hex'", "SET extra_float_digits TO 1"}, `(p) INCLUDE (d, z, b, f)=("(4,5),(1,2)") INCLUDE (2000-01-01, "2000-01-01 00:00:00+00", "\\x00ff5c", 1.2345678901234567)`},
			{[]string{"SET datestyle TO 'SQL, DMY'", "SET TIME ZONE 'UTC'", "SET bytea_output TO 'escape'", "SET extra_float_digits TO 0"}, `(p) INCLUDE (d, z, b, f)=("(4,5),(1,2)") INCLUDE (01/01/2000, "01/01/2000 00:00:00 UTC", "\\000\\377\\\\", 1.23456789012346)`},
		}
		for _, tc := range cases {
			for _, setting := range tc.settings {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(setting, 0))
			}
			s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(8 + len(data)), false, tc.want}})
			s.Args[1] = "gist_environment_idx"
			gistBoth(t, p, b, c, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
	})
}

func TestReferencePageinspectGISTRegclassEnvironment(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"SET search_path TO public", "SET quote_all_identifiers TO off", `CREATE TABLE gist_part."Target Name"(n integer)`, "CREATE TABLE public.gist_regclass(p point,v regclass)", "CREATE INDEX gist_regclass_idx ON public.gist_regclass USING gist(p) INCLUDE(v)"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		var oid uint32
		if err := c.QueryRowContext(p.Ctx, `SELECT 'gist_part."Target Name"'::regclass::oid`).Scan(&oid); err != nil {
			t.Fatal(err)
		}
		page := gistImage(1, gistTuple(append(gistBox(), brinLE32(oid)...), nil))
		q := gistQuery(2)
		st, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		check := func(want string) {
			s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(44), false, `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (` + want + `)`}})
			s.Args[1] = "public.gist_regclass_idx"
			gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, gistMetadata(s, b.PG, false))
		}
		check(`"gist_part.""Target Name"""`)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET search_path TO gist_part,public", 0))
		check(`"""Target Name"""`)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(`ALTER TABLE gist_part."Target Name" RENAME TO renamed_target`, 0))
		check("renamed_target")
	})
}

func TestReferencePageinspectGISTAliasEnvironment(t *testing.T) {
	const roleName = "gist_alias_role"
	fixture.RoleReferenceCleanup(t, []string{roleName})
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE ROLE "+roleName, 0))
		for _, q := range []string{"SET search_path TO public", "SET quote_all_identifiers TO off", "CREATE TYPE gist_part.alias_enum AS ENUM ('x')", "CREATE TABLE public.gist_alias(p point,t regtype,r regrole,a aclitem)", "CREATE INDEX gist_alias_idx ON public.gist_alias USING gist(p) INCLUDE(t,r,a)"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		typeOID := gistTypeOID(t, p, c, "gist_part.alias_enum")
		var roleOID uint32
		if err := c.QueryRowContext(p.Ctx, "SELECT oid FROM pg_roles WHERE rolname='gist_alias_role'").Scan(&roleOID); err != nil {
			t.Fatal(err)
		}
		data := gistAppend(gistBox(), brinLE32(typeOID), 4, false)
		data = gistAppend(data, brinLE32(roleOID), 4, false)
		acl := append(brinLE32(roleOID), brinLE32(roleOID)...)
		acl = append(acl, brinLE64(uint64(2)<<32|2)...)
		data = gistAppend(data, acl, 8, false)
		page := gistImage(1, gistTuple(data, nil))
		q := gistQuery(2)
		st, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		check := func(typ, role string) {
			want := `(p) INCLUDE (t, r, a)=("(4,5),(1,2)") INCLUDE (` + typ + ", " + role + ", " + role + "=r*/" + role + ")"
			s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(64), false, want}})
			s.Args[1] = "public.gist_alias_idx"
			gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, gistMetadata(s, b.PG, false))
		}
		check("gist_part.alias_enum", roleName)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET search_path TO gist_part,public", 0))
		check("alias_enum", roleName)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER TYPE gist_part.alias_enum RENAME TO alias_renamed", 0))
		check("alias_renamed", roleName)
	})
}
