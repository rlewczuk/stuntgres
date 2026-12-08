package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationPhysicalAliases(t *testing.T) {
	for _, tc := range []struct {
		typ, value, identity string
		oid                  int
	}{
		{"regclass", "nte_alias_relation", "SELECT oid FROM pg_class WHERE relname='nte_alias_relation'", 2205},
		{"regtype", "nte_alias_enum", "SELECT oid FROM pg_type WHERE typname='nte_alias_enum'", 2206},
		{"regproc", "nte_alias_function", "SELECT oid FROM pg_proc WHERE proname='nte_alias_function'", 24},
		{"regprocedure", "nte_alias_function()", "SELECT oid FROM pg_proc WHERE proname='nte_alias_function'", 2202},
		{"regoper", "551", "SELECT oid FROM pg_operator WHERE oprname='+' AND oprleft=23 AND oprright=23", 2203},
		{"regoperator", "+(integer,integer)", "SELECT oid FROM pg_operator WHERE oprname='+' AND oprleft=23 AND oprright=23", 2204},
		{"regrole", "nte_alias_role", "SELECT oid FROM pg_roles WHERE rolname='nte_alias_role'", 4096},
		{"regnamespace", "nte_alias_schema", "SELECT oid FROM pg_namespace WHERE nspname='nte_alias_schema'", 4089},
		{"regcollation", "\"C\"", "SELECT oid FROM pg_collation WHERE collname='C'", 4191},
		{"regconfig", "pg_catalog.english", "SELECT oid FROM pg_ts_config WHERE cfgname='english'", 3734},
		{"regdictionary", "pg_catalog.english_stem", "SELECT oid FROM pg_ts_dict WHERE dictname='english_stem'", 3769},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			// Isolate owner setup as well as table teardown: a genuine native
			// output-authority failure must not mask independent alias cases.
			fixture.SchemaReferenceCleanup(t, "nte_alias_schema")
			fixture.RoleReferenceCleanup(t, []string{"nte_alias_role"})
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					nodeTreeExec(t, p, b, "CREATE SCHEMA nte_alias_schema", "CREATE ROLE nte_alias_role", "CREATE TYPE nte_alias_enum AS ENUM('x')", "CREATE TABLE nte_alias_relation(v integer)", "CREATE FUNCTION nte_alias_function() RETURNS integer RETURN 1")
					defer nodeTreeExec(t, p, b, "DROP TABLE IF EXISTS nte_alias_values")
					id := ntePhysicalIdentity(t, p, b, tc.identity)
					typ, value, extra := tc.typ, tc.value, ""
					payload := fixture.NodeTreeIntDatum(tc.oid, 4, nteOIDBytes(id, 8))
					if tc.typ == "regrole" {
						// Released dependency.c forbids scalar non-NULL REGROLE
						// Consts. The existing opaque array default is admitted
						// (regrole_controls_test.go), and retains this real role slot.
						typ, value = "regrole[]", "{"+tc.value+"}"
						payload = nteByrefConst(4097, 0, -1, 28, "112 0 0 0 1 0 0 0 0 0 0 0 0 16 0 0 1 0 0 0 1 0 0 0 "+nteOIDBytes(id, 4))
						extra = ",n regrole GENERATED ALWAYS AS(NULL::regrole) STORED"
					}
					nodeTreeExec(t, p, b, "CREATE TABLE nte_alias_values(v "+typ+" DEFAULT '"+value+"'::"+typ+extra+")")
					fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_alias_values'::regclass AND adnum=1", payload, nil, "")
					if tc.typ == "regrole" {
						fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_alias_values'::regclass AND adnum=2", fixture.NodeTreeNull(4096, 4, true, 0), nil, "")
					}
				})
			}
		})
	}
}

func TestReferenceNodeTreeExactRepresentationPhysicalACL(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE ROLE nte_acl_grantee", "CREATE ROLE nte_acl_grantor")
			defer nodeTreeExec(t, p, b, "DROP TABLE IF EXISTS nte_acl", "DROP ROLE nte_acl_grantee", "DROP ROLE nte_acl_grantor")
			grantee := ntePhysicalIdentity(t, p, b, "SELECT oid FROM pg_roles WHERE rolname='nte_acl_grantee'")
			grantor := ntePhysicalIdentity(t, p, b, "SELECT oid FROM pg_roles WHERE rolname='nte_acl_grantor'")
			// ACL_SELECT=2, grant option occupies the corresponding high word.
			image := nteOIDBytes(grantee, 4) + " " + nteOIDBytes(grantor, 4) + " 2 0 0 0 2 0 0 0"
			public := "0 0 0 0 " + nteOIDBytes(grantor, 4) + " 2 0 0 0 0 0 0 0"
			nodeTreeExec(t, p, b, "CREATE TABLE nte_acl(a aclitem DEFAULT 'nte_acl_grantee=r*/nte_acl_grantor'::aclitem,p aclitem DEFAULT '=r/nte_acl_grantor'::aclitem,n aclitem[] DEFAULT '{nte_acl_grantee=r*/nte_acl_grantor}'::aclitem[])")
			for _, tc := range []struct{ column, payload string }{
				{"a", nteByrefConst(1033, 0, 16, 16, image)},
				{"p", nteByrefConst(1033, 0, 16, 16, public)},
				{"n", nteByrefConst(1034, 0, -1, 40, "-96 0 0 0 1 0 0 0 0 0 0 0 9 4 0 0 1 0 0 0 1 0 0 0 "+image)},
			} {
				query := "SELECT d.adbin FROM pg_attrdef d JOIN pg_attribute a ON a.attrelid=d.adrelid AND a.attnum=d.adnum WHERE d.adrelid='nte_acl'::regclass AND a.attname='" + tc.column + "'"
				fixture.NodeTreeRoutes(t, p, b, query, tc.payload, nil, "")
			}
		})
	}
}
