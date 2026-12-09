package reference_test

import (
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

// TestReferenceSystemCatalogIndexLocalLifecycle verifies database-local catalog
// index keys across create, rename, schema move, drop and recreate through
// direct and same held-prepared statements.
func TestReferenceSystemCatalogIndexLocalLifecycle(t *testing.T) {
	sysIndexRoutes(t, func(t *testing.T, prepared bool) {
		fixture.RoleReferenceCleanup(t, []string{"sir_local_owner"})
		fixture.SchemaReferenceCleanup(t, "sir_a", "sir_b", "sir_a_renamed")
		p := fixture.NewScenario(t)
		sysIndexCases(t, p, func(c *sysIndexCase) {
			c.prepared = prepared
			sysIndexLocalLifecycle(c)
		})
	})
}

func sysIndexLocalLifecycle(c *sysIndexCase) {
	c.exec(
		"CREATE SCHEMA sir_a",
		"CREATE SCHEMA sir_b",
		"CREATE TABLE sir_a.sir_t(a int,b text)",
		"CREATE INDEX sir_ix ON sir_a.sir_t(a)",
		"CREATE INDEX sir_ix2 ON sir_a.sir_t(b)",
		"CREATE INDEX sir_ix3 ON sir_a.sir_t(a,b)",
	)
	a := c.oid("SELECT oid FROM pg_namespace WHERE nspname='sir_a'")
	b := c.oid("SELECT oid FROM pg_namespace WHERE nspname='sir_b'")
	table := c.oid("SELECT oid FROM pg_class WHERE relname='sir_t' AND relnamespace=$1::oid", a)
	ix := c.oid("SELECT oid FROM pg_class WHERE relname='sir_ix' AND relnamespace=$1::oid", a)
	ix2 := c.oid("SELECT oid FROM pg_class WHERE relname='sir_ix2' AND relnamespace=$1::oid", a)
	ix3 := c.oid("SELECT oid FROM pg_class WHERE relname='sir_ix3' AND relnamespace=$1::oid", a)
	if table == ix || table == ix2 || table == ix3 || ix == ix2 || ix == ix3 || ix2 == ix3 {
		c.t.Fatal("distinct relation identities required")
	}

	classByOID := "SELECT oid,relname,relnamespace FROM pg_class WHERE oid=$1::oid"
	classByName := "SELECT oid,relname,relnamespace FROM pg_class WHERE relname=$1::name AND relnamespace=$2::oid"
	checkClass := func(name string, namespace int64) {
		c.both(fixture.Select(classByOID, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, [][]any{{table, name, namespace}}, table))
		c.both(fixture.Select(classByName, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, [][]any{{table, name, namespace}}, name, namespace))
	}
	checkClass("sir_t", a)

	// Namespace rename preserves OID and relation linkage.
	c.exec("ALTER SCHEMA sir_a RENAME TO sir_a_renamed")
	c.both(fixture.Select("SELECT oid,nspname FROM pg_namespace WHERE oid=$1::oid", []string{"oid", "nspname"}, []string{"OID", "NAME"}, [][]any{{a, "sir_a_renamed"}}, a))
	c.both(fixture.Select("SELECT oid,nspname FROM pg_namespace WHERE nspname='sir_a'", []string{"oid", "nspname"}, []string{"OID", "NAME"}, nil))
	checkClass("sir_t", a)
	c.exec("ALTER SCHEMA sir_a_renamed RENAME TO sir_a")

	// pg_attribute key probes and stable surviving attnums.
	attrQ := "SELECT attnum,attname,attisdropped FROM pg_attribute WHERE attrelid=$1::oid AND attnum>0 ORDER BY attnum"
	checkAttrs := func(rows [][]any) {
		c.both(fixture.Select(attrQ, []string{"attnum", "attname", "attisdropped"}, []string{"INT2", "NAME", "BOOL"}, rows, table))
	}
	checkAttrs([][]any{{int64(1), "a", false}, {int64(2), "b", false}})

	// pg_index 3-index indrelid multiplicity and indexrelid uniqueness.
	type idxPair struct {
		oid int64
		key string
	}
	indexRows := func(pairs []idxPair) [][]any {
		sorted := slices.Clone(pairs)
		slices.SortFunc(sorted, func(x, y idxPair) int {
			if x.oid < y.oid {
				return -1
			}
			if x.oid > y.oid {
				return 1
			}
			return 0
		})
		rows := make([][]any, len(sorted))
		for i, p := range sorted {
			rows[i] = []any{p.oid, table, p.key}
		}
		return rows
	}
	checkIndexes := func(pairs []idxPair) {
		c.both(fixture.Select("SELECT indexrelid,indrelid,indkey FROM pg_index WHERE indrelid=$1::oid ORDER BY indexrelid",
			[]string{"indexrelid", "indrelid", "indkey"}, []string{"OID", "OID", "INT2VECTOR"}, indexRows(pairs), table))
		c.count("SELECT count(*) AS n FROM pg_index WHERE indrelid=$1::oid", int64(len(pairs)), table)
		for _, p := range pairs {
			c.count("SELECT count(*) AS n FROM pg_index WHERE indexrelid=$1::oid", 1, p.oid)
		}
	}
	threeIndexes := []idxPair{{ix, "1"}, {ix2, "2"}, {ix3, "1 2"}}
	checkIndexes(threeIndexes)

	// Table RENAME and SET SCHEMA preserve OID and all three indexes.
	c.exec("ALTER TABLE sir_a.sir_t RENAME TO sir_r")
	checkClass("sir_r", a)
	c.both(fixture.Select(classByName, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, nil, "sir_t", a))
	c.exec("ALTER TABLE sir_a.sir_r SET SCHEMA sir_b")
	checkClass("sir_r", b)
	c.both(fixture.Select(classByName, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, nil, "sir_r", a))
	checkIndexes(threeIndexes)

	// Index RENAME keeps indexrelid and indrelid.
	c.exec("ALTER INDEX sir_b.sir_ix RENAME TO sir_renamed_ix")
	c.both(fixture.Select(classByOID, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, [][]any{{ix, "sir_renamed_ix", b}}, ix))
	c.both(fixture.Select(classByName, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, [][]any{{ix, "sir_renamed_ix", b}}, "sir_renamed_ix", b))

	// Column RENAME, DROP and ADD preserve surviving attnums and record dropped tombstone.
	c.exec("ALTER TABLE sir_b.sir_r RENAME COLUMN a TO aa")
	checkAttrs([][]any{{int64(1), "aa", false}, {int64(2), "b", false}})
	c.both(fixture.Select("SELECT attnum,attname FROM pg_attribute WHERE attrelid=$1::oid AND attname=$2::name",
		[]string{"attnum", "attname"}, []string{"INT2", "NAME"}, [][]any{{int64(1), "aa"}}, table, "aa"))
	c.both(fixture.Select("SELECT attnum,attname FROM pg_attribute WHERE attrelid=$1::oid AND attname=$2::name",
		[]string{"attnum", "attname"}, []string{"INT2", "NAME"}, nil, table, "a"))
	// Dropping column b also cascades sir_ix2 and sir_ix3 while leaving sir_renamed_ix on attnum 1.
	c.exec("ALTER TABLE sir_b.sir_r DROP COLUMN b")
	checkAttrs([][]any{{int64(1), "aa", false}, {int64(2), "........pg.dropped.2........", true}})
	checkIndexes([]idxPair{{ix, "1"}})
	c.exec("ALTER TABLE sir_b.sir_r ADD COLUMN c text")
	checkAttrs([][]any{{int64(1), "aa", false}, {int64(2), "........pg.dropped.2........", true}, {int64(3), "c", false}})
	c.both(fixture.Select("SELECT attnum,attname FROM pg_attribute WHERE attrelid=$1::oid AND attnum=3",
		[]string{"attnum", "attname"}, []string{"INT2", "NAME"}, [][]any{{int64(3), "c"}}, table))

	// pg_attrdef lifecycle: SET, replace (fresh OID), DROP.
	c.exec("ALTER TABLE sir_b.sir_r ALTER COLUMN aa SET DEFAULT 7")
	def := c.oid("SELECT oid FROM pg_attrdef WHERE adrelid=$1::oid AND adnum=1", table)
	defaultRows := func(id, value int64) {
		c.both(fixture.Select("SELECT oid,adrelid,adnum,pg_get_expr(adbin,adrelid) AS expression FROM pg_attrdef WHERE adrelid=$1::oid",
			[]string{"oid", "adrelid", "adnum", "expression"}, []string{"OID", "OID", "INT2", "TEXT"},
			[][]any{{id, table, int64(1), sysIndexOID(value)}}, table))
		c.both(fixture.Select("SELECT oid,adrelid,adnum FROM pg_attrdef WHERE oid=$1::oid",
			[]string{"oid", "adrelid", "adnum"}, []string{"OID", "OID", "INT2"}, [][]any{{id, table, int64(1)}}, id))
	}
	defaultRows(def, 7)
	c.exec("ALTER TABLE sir_b.sir_r ALTER COLUMN aa SET DEFAULT 8")
	newDef := c.oid("SELECT oid FROM pg_attrdef WHERE adrelid=$1::oid AND adnum=1", table)
	if newDef == def {
		c.t.Fatal("default replacement reused retired pg_attrdef identity")
	}
	c.both(fixture.Select("SELECT oid,adrelid,adnum FROM pg_attrdef WHERE oid=$1::oid",
		[]string{"oid", "adrelid", "adnum"}, []string{"OID", "OID", "INT2"}, nil, def))
	defaultRows(newDef, 8)
	c.exec("ALTER TABLE sir_b.sir_r ALTER COLUMN aa DROP DEFAULT")
	c.both(fixture.Select("SELECT oid,adrelid,adnum,pg_get_expr(adbin,adrelid) AS expression FROM pg_attrdef WHERE adrelid=$1::oid",
		[]string{"oid", "adrelid", "adnum", "expression"}, []string{"OID", "OID", "INT2", "TEXT"}, nil, table))
	c.both(fixture.Select("SELECT oid,adrelid,adnum FROM pg_attrdef WHERE oid=$1::oid",
		[]string{"oid", "adrelid", "adnum"}, []string{"OID", "OID", "INT2"}, nil, newDef))

	// pg_constraint: nonunique conname across two tables vs (conrelid, contypid, conname) uniqueness.
	c.exec("CREATE TABLE sir_a.sir_other(a int CONSTRAINT sir_ck CHECK(a>0))", "ALTER TABLE sir_b.sir_r ADD CONSTRAINT sir_ck CHECK(aa>0)")
	other := c.oid("SELECT oid FROM pg_class WHERE relname='sir_other' AND relnamespace=$1::oid", a)
	ckRows := [][]any{{"sir_ck", table, int64(0)}, {"sir_ck", other, int64(0)}}
	if other < table {
		ckRows[0], ckRows[1] = ckRows[1], ckRows[0]
	}
	c.both(fixture.Select("SELECT conname,conrelid,contypid FROM pg_constraint WHERE conname='sir_ck' ORDER BY conrelid",
		[]string{"conname", "conrelid", "contypid"}, []string{"NAME", "OID", "OID"}, ckRows))
	for _, id := range []int64{table, other} {
		c.count("SELECT count(*) AS n FROM pg_constraint WHERE conrelid=$1::oid AND contypid=0 AND conname='sir_ck'", 1, id)
	}
	c.exec("ALTER TABLE sir_b.sir_r RENAME CONSTRAINT sir_ck TO sir_ck_renamed")
	c.count("SELECT count(*) AS n FROM pg_constraint WHERE conname='sir_ck'", 1)
	c.count("SELECT count(*) AS n FROM pg_constraint WHERE conrelid=$1::oid AND contypid=0 AND conname='sir_ck_renamed'", 1, table)
	c.exec("ALTER TABLE sir_b.sir_r DROP CONSTRAINT sir_ck_renamed")
	c.count("SELECT count(*) AS n FROM pg_constraint WHERE conrelid=$1::oid AND conname='sir_ck_renamed'", 0, table)

	// Views, sequences, types, overloaded routines, pg_depend and pg_shdepend multiplicities.
	sysIndexLocalDefinitions(c, a, b, table)

	// DROP + CREATE same name allocates a fresh pg_class OID; old OID probe returns empty.
	c.exec("DROP TABLE sir_b.sir_r")
	c.both(fixture.Select(classByOID, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, nil, table))
	c.count("SELECT count(*) AS n FROM pg_index WHERE indrelid=$1::oid", 0, table)
	c.exec("CREATE TABLE sir_b.sir_r(aa int,c text)")
	fresh := c.oid("SELECT oid FROM pg_class WHERE relname='sir_r' AND relnamespace=$1::oid", b)
	if fresh == table {
		c.t.Fatal("drop/recreate resurrected retired relation identity")
	}
	c.both(fixture.Select(classByOID, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, nil, table))
	c.both(fixture.Select(classByOID, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, [][]any{{fresh, "sir_r", b}}, fresh))
	c.exec("DROP SCHEMA sir_a CASCADE", "DROP SCHEMA sir_b CASCADE")
}

func sysIndexLocalDefinitions(c *sysIndexCase, a, b, table int64) {
	c.exec(
		"CREATE VIEW sir_b.sir_v AS SELECT aa FROM sir_b.sir_r",
		"CREATE VIEW sir_b.sir_v2 AS SELECT aa FROM sir_b.sir_r",
		"CREATE SEQUENCE sir_b.sir_seq",
		"CREATE TYPE sir_b.sir_enum AS ENUM('red','blue')",
		"CREATE DOMAIN sir_b.sir_domain AS int CONSTRAINT sir_dom_ck CHECK(VALUE>0)",
		"CREATE TYPE sir_b.sir_composite AS (x int,y text)",
		"CREATE FUNCTION sir_b.sir_f(int) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT 1'",
		"CREATE FUNCTION sir_b.sir_f(text) RETURNS int LANGUAGE SQL IMMUTABLE AS 'SELECT 2'",
	)
	c.both(fixture.Select("SELECT c.relname,r.rulename,r.ev_class=c.oid AS linked FROM pg_rewrite r JOIN pg_class c ON c.oid=r.ev_class WHERE c.relname='sir_v'",
		[]string{"relname", "rulename", "linked"}, []string{"NAME", "NAME", "BOOL"}, [][]any{{"sir_v", "_RETURN", true}}))
	c.both(fixture.Select("SELECT c.relname,s.seqtypid,s.seqincrement FROM pg_sequence s JOIN pg_class c ON c.oid=s.seqrelid WHERE c.relname='sir_seq'",
		[]string{"relname", "seqtypid", "seqincrement"}, []string{"NAME", "OID", "INT8"}, [][]any{{"sir_seq", int64(20), int64(1)}}))
	c.both(fixture.Select("SELECT typname,typtype FROM pg_type WHERE typname IN ('sir_enum','sir_domain','sir_composite') ORDER BY typname",
		[]string{"typname", "typtype"}, []string{"NAME", "CHAR"}, [][]any{{"sir_composite", "c"}, {"sir_domain", "d"}, {"sir_enum", "e"}}))
	c.both(fixture.Select("SELECT e.enumlabel,e.enumsortorder FROM pg_enum e JOIN pg_type t ON t.oid=e.enumtypid WHERE t.typname='sir_enum' ORDER BY e.enumsortorder",
		[]string{"enumlabel", "enumsortorder"}, []string{"NAME", "FLOAT4"}, [][]any{{"red", float64(1)}, {"blue", float64(2)}}))

	// Domain constraint keyed by contypid (conrelid = 0).
	domainOID := c.oid("SELECT oid FROM pg_type WHERE typname='sir_domain' AND typnamespace=$1::oid", b)
	c.both(fixture.Select("SELECT conname,conrelid,contypid FROM pg_constraint WHERE contypid=$1::oid",
		[]string{"conname", "conrelid", "contypid"}, []string{"NAME", "OID", "OID"}, [][]any{{"sir_dom_ck", int64(0), domainOID}}, domainOID))

	// pg_proc overloads distinguished by typed oidvector proargtypes.
	routineQ := "SELECT proname,proargtypes,proargtypes[0] AS argument,array_lower(proargtypes,1) AS lower_bound FROM pg_proc WHERE pronamespace=$1::oid AND proname='sir_f' ORDER BY proargtypes"
	c.both(fixture.Select(routineQ, []string{"proname", "proargtypes", "argument", "lower_bound"}, []string{"NAME", "OIDVECTOR", "OID", "INT4"},
		[][]any{{"sir_f", "23", int64(23), int64(0)}, {"sir_f", "25", int64(25), int64(0)}}, b))
	c.both(fixture.Select("SELECT sir_b.sir_f(9) AS integer_result,sir_b.sir_f('x'::text) AS text_result",
		[]string{"integer_result", "text_result"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(2)}}))
	for _, sig := range []string{"23", "25"} {
		c.count("SELECT count(*) AS n FROM pg_proc WHERE proname='sir_f' AND proargtypes=$1::oidvector AND pronamespace=$2::oid", 1, sig, b)
	}

	// pg_depend endpoint multiplicity: two views referencing the same table column.
	c.count("SELECT count(*) AS n FROM pg_depend WHERE refclassid=1259 AND refobjid=$1::oid AND refobjsubid=1 AND classid=2618", 2, table)
	c.both(fixture.Select("SELECT v.relname,d.refobjsubid,d.deptype FROM pg_depend d JOIN pg_rewrite r ON d.classid=2618 AND d.objid=r.oid JOIN pg_class v ON v.oid=r.ev_class WHERE v.relname IN ('sir_v','sir_v2') AND d.refclassid=1259 AND d.refobjid=$1::oid ORDER BY v.relname",
		[]string{"relname", "refobjsubid", "deptype"}, []string{"NAME", "INT4", "CHAR"},
		[][]any{{"sir_v", int64(1), "n"}, {"sir_v2", int64(1), "n"}}, table))

	// pg_shdepend endpoint multiplicity: one role referenced as owner of two tables.
	c.exec(
		"CREATE ROLE sir_local_owner",
		"CREATE TABLE sir_b.sir_owned_1(id int)",
		"CREATE TABLE sir_b.sir_owned_2(id int)",
		"ALTER TABLE sir_b.sir_owned_1 OWNER TO sir_local_owner",
		"ALTER TABLE sir_b.sir_owned_2 OWNER TO sir_local_owner",
	)
	ownerOID := c.oid("SELECT oid FROM pg_authid WHERE rolname='sir_local_owner'")
	c.count("SELECT count(*) AS n FROM pg_shdepend WHERE refclassid=1260 AND refobjid=$1::oid AND classid=1259 AND deptype='o'", 2, ownerOID)
	c.exec("DROP TABLE sir_b.sir_owned_1,sir_b.sir_owned_2")
	c.count("SELECT count(*) AS n FROM pg_shdepend WHERE refclassid=1260 AND refobjid=$1::oid", 0, ownerOID)
	c.exec("DROP ROLE sir_local_owner")

	// Rename and schema move for views, sequences, types, domains and overloaded functions.
	sysIndexLocalMoves(c, a, b)

	c.exec(
		"DROP VIEW sir_b.sir_v,sir_b.sir_v2",
		"DROP SEQUENCE sir_b.sir_seq",
		"DROP FUNCTION sir_b.sir_f(int),sir_b.sir_f(text)",
		"DROP TYPE sir_b.sir_composite,sir_b.sir_enum",
		"DROP DOMAIN sir_b.sir_domain",
	)
	c.both(fixture.Select(routineQ, []string{"proname", "proargtypes", "argument", "lower_bound"}, []string{"NAME", "OIDVECTOR", "OID", "INT4"}, nil, b))
	c.count("SELECT count(*) AS n FROM pg_sequence s JOIN pg_class c ON c.oid=s.seqrelid WHERE c.relname='sir_seq'", 0)
	c.count("SELECT count(*) AS n FROM pg_type WHERE typname IN ('sir_enum','sir_domain','sir_composite')", 0)
	c.count("SELECT count(*) AS n FROM pg_constraint WHERE contypid=$1::oid", 0, domainOID)
}

func sysIndexLocalMoves(c *sysIndexCase, a, b int64) {
	classQ := "SELECT oid,relname,relnamespace FROM pg_class WHERE oid=$1::oid"
	for _, obj := range []struct{ kind, name string }{{"VIEW", "sir_v"}, {"SEQUENCE", "sir_seq"}} {
		id := c.oid("SELECT oid FROM pg_class WHERE relname=$1 AND relnamespace=$2::oid", obj.name, b)
		check := func(name string, namespace int64) {
			c.both(fixture.Select(classQ, []string{"oid", "relname", "relnamespace"}, []string{"OID", "NAME", "OID"}, [][]any{{id, name, namespace}}, id))
			if obj.kind == "VIEW" {
				c.both(fixture.Select("SELECT ev_class,rulename FROM pg_rewrite WHERE ev_class=$1::oid", []string{"ev_class", "rulename"}, []string{"OID", "NAME"}, [][]any{{id, "_RETURN"}}, id))
			} else {
				c.both(fixture.Select("SELECT seqrelid,seqtypid FROM pg_sequence WHERE seqrelid=$1::oid", []string{"seqrelid", "seqtypid"}, []string{"OID", "OID"}, [][]any{{id, int64(20)}}, id))
			}
		}
		check(obj.name, b)
		renamed := obj.name + "_renamed"
		c.exec("ALTER " + obj.kind + " sir_b." + obj.name + " RENAME TO " + renamed)
		check(renamed, b)
		c.exec("ALTER " + obj.kind + " sir_b." + renamed + " SET SCHEMA sir_a")
		check(renamed, a)
		c.exec("ALTER " + obj.kind + " sir_a." + renamed + " SET SCHEMA sir_b")
		check(renamed, b)
		c.exec("ALTER " + obj.kind + " sir_b." + renamed + " RENAME TO " + obj.name)
		check(obj.name, b)
	}
	typeQ := "SELECT oid,typname,typnamespace,typtype FROM pg_type WHERE oid=$1::oid"
	for _, obj := range []struct{ kind, name, category string }{{"TYPE", "sir_enum", "e"}, {"DOMAIN", "sir_domain", "d"}, {"TYPE", "sir_composite", "c"}} {
		id := c.oid("SELECT oid FROM pg_type WHERE typname=$1 AND typnamespace=$2::oid", obj.name, b)
		check := func(name string, namespace int64) {
			c.both(fixture.Select(typeQ, []string{"oid", "typname", "typnamespace", "typtype"}, []string{"OID", "NAME", "OID", "CHAR"}, [][]any{{id, name, namespace, obj.category}}, id))
		}
		check(obj.name, b)
		renamed := obj.name + "_renamed"
		c.exec("ALTER " + obj.kind + " sir_b." + obj.name + " RENAME TO " + renamed)
		check(renamed, b)
		c.exec("ALTER " + obj.kind + " sir_b." + renamed + " SET SCHEMA sir_a")
		check(renamed, a)
		c.exec("ALTER " + obj.kind + " sir_a." + renamed + " SET SCHEMA sir_b")
		check(renamed, b)
		c.exec("ALTER " + obj.kind + " sir_b." + renamed + " RENAME TO " + obj.name)
		check(obj.name, b)
	}
	intFn := c.oid("SELECT oid FROM pg_proc WHERE proname='sir_f' AND pronamespace=$1::oid AND proargtypes='23'::oidvector", b)
	textFn := c.oid("SELECT oid FROM pg_proc WHERE proname='sir_f' AND pronamespace=$1::oid AND proargtypes='25'::oidvector", b)
	if intFn == textFn {
		c.t.Fatal("typed overload identities collapsed")
	}
	procQ := "SELECT oid,proname,pronamespace,proargtypes,proargtypes[0] AS argument FROM pg_proc WHERE oid=$1::oid"
	checkFn := func(id int64, name string, namespace int64, sig string, arg int64) {
		c.both(fixture.Select(procQ, []string{"oid", "proname", "pronamespace", "proargtypes", "argument"}, []string{"OID", "NAME", "OID", "OIDVECTOR", "OID"}, [][]any{{id, name, namespace, sig, arg}}, id))
	}
	checkFn(intFn, "sir_f", b, "23", 23)
	checkFn(textFn, "sir_f", b, "25", 25)
	c.exec("ALTER FUNCTION sir_b.sir_f(int) RENAME TO sir_g")
	checkFn(intFn, "sir_g", b, "23", 23)
	checkFn(textFn, "sir_f", b, "25", 25)
	c.exec("ALTER FUNCTION sir_b.sir_g(int) SET SCHEMA sir_a")
	checkFn(intFn, "sir_g", a, "23", 23)
	checkFn(textFn, "sir_f", b, "25", 25)
	c.exec("ALTER FUNCTION sir_a.sir_g(int) RENAME TO sir_f")
	checkFn(intFn, "sir_f", a, "23", 23)
	c.exec("ALTER FUNCTION sir_a.sir_f(int) SET SCHEMA sir_b")
	checkFn(intFn, "sir_f", b, "23", 23)
	checkFn(textFn, "sir_f", b, "25", 25)
}
