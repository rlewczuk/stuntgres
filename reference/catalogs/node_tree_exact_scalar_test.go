package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func nodeTreeExec(t *testing.T, p *fixture.Pair, b fixture.Backend, statements ...string) {
	t.Helper()
	for _, q := range statements {
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec(q, 0))
	}
}

func nodeTreeAttributeQuery(column string) string {
	return "SELECT d.adbin FROM pg_attrdef d JOIN pg_attribute a ON a.attrelid=d.adrelid AND a.attnum=d.adnum WHERE d.adrelid='nte_scalar'::regclass AND a.attname='" + column + "'"
}

func TestReferenceNodeTreeExactRepresentationAttributeDefaults(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE TABLE nte_scalar(a integer, d integer DEFAULT 1, g integer GENERATED ALWAYS AS(a+1) STORED, n integer DEFAULT NULL, gn integer GENERATED ALWAYS AS(NULL::integer) STORED)")
			fixture.NodeTreeRoutes(t, p, b, nodeTreeAttributeQuery("d"), fixture.NodeTreeIntOne, func() {
				nodeTreeExec(t, p, b, "ALTER TABLE nte_scalar ALTER COLUMN d SET DEFAULT 2")
			}, fixture.NodeTreeIntDatum(23, 4, "2 0 0 0 0 0 0 0"))
			generated := fixture.NodeTreeIntOp(551, 23, fixture.NodeTreeVar(1, 1, 23, 0), fixture.NodeTreeIntOne)
			fixture.NodeTreeRoutes(t, p, b, nodeTreeAttributeQuery("g"), generated, nil, "")
			// PostgreSQL omits an unadorned DEFAULT NULL; use generated NULL for
			// a real typed-null Const producer rather than mistaking SQL absence.
			null := fixture.NodeTreeNull(23, 4, true, 0)
			fixture.NodeTreeRead(t, p, b, b.DB, nodeTreeAttributeQuery("gn"), &null)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_scalar(a) VALUES(2)", 1))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT a,d,g,gn FROM nte_scalar", []string{"a", "d", "g", "gn"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(2), int64(2), int64(3), nil}}))
		})
	}
}

func TestReferenceNodeTreeExactRepresentationConst(t *testing.T) {
	// Physical bytes are independently specified little-endian linux/amd64
	// Datum values, including signed C-char output and negative sign extension.
	for _, tc := range []struct{ name, typ, expression, payload string }{
		{"int4_one", "integer", "1", fixture.NodeTreeIntOne},
		{"int4_negative", "integer", "'-1'::integer", fixture.NodeTreeIntDatum(23, 4, "-1 -1 -1 -1 -1 -1 -1 -1")},
		{"int4_minimum", "integer", "'-2147483648'::integer", fixture.NodeTreeIntDatum(23, 4, "0 0 0 -128 -1 -1 -1 -1")},
		{"int4_maximum", "integer", "2147483647", fixture.NodeTreeIntDatum(23, 4, "-1 -1 -1 127 0 0 0 0")},
		{"int8_minimum", "bigint", "'-9223372036854775808'::bigint", fixture.NodeTreeIntDatum(20, 8, "0 0 0 0 0 0 0 -128")},
		{"int8_maximum", "bigint", "9223372036854775807", fixture.NodeTreeIntDatum(20, 8, "-1 -1 -1 -1 -1 -1 -1 127")},
		{"boolean", "boolean", "true", fixture.NodeTreeIntDatum(16, 1, "1 0 0 0 0 0 0 0")},
		{"multibyte", "text", "'é'", fixture.NodeTreeTextEAcute},
		{"empty_text", "text", "''", "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 4 [ 16 0 0 0 ]}"},
		{"int2_negative", "smallint", "'-1'::smallint", fixture.NodeTreeIntDatum(21, 2, "-1 -1 -1 -1 -1 -1 -1 -1")},
		{"int2_minimum", "smallint", "'-32768'::smallint", fixture.NodeTreeIntDatum(21, 2, "0 -128 -1 -1 -1 -1 -1 -1")},
		{"numeric_zero", "numeric", "'0'::numeric", "{CONST :consttype 1700 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 6 [ 24 0 0 0 0 -128 ]}"},
		{"numeric_one", "numeric", "'1'::numeric", "{CONST :consttype 1700 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 8 [ 32 0 0 0 0 -128 1 0 ]}"},
		{"array", "integer[]", "'{1}'::integer[]", "{CONST :consttype 1007 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 28 [ 112 0 0 0 1 0 0 0 0 0 0 0 23 0 0 0 1 0 0 0 1 0 0 0 1 0 0 0 ]}"},
		{"range", "int4range", "'[1,2)'::int4range", "{CONST :consttype 3904 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 17 [ 68 0 0 0 64 15 0 0 1 0 0 0 2 0 0 0 2 ]}"},
		{"false", "boolean", "false", fixture.NodeTreeIntDatum(16, 1, "0 0 0 0 0 0 0 0")},
		{"date_epoch", "date", "DATE '2000-01-01'", fixture.NodeTreeIntDatum(1082, 4, "0 0 0 0 0 0 0 0")},
		{"timestamp_epoch", "timestamp", "TIMESTAMP '2000-01-01 00:00:00'", fixture.NodeTreeIntDatum(1114, 8, "0 0 0 0 0 0 0 0")},
		{"time_zero", "time", "TIME '00:00:00'", fixture.NodeTreeIntDatum(1083, 8, "0 0 0 0 0 0 0 0")},
		{"float8_one", "double precision", "'1'::double precision", fixture.NodeTreeIntDatum(701, 8, "0 0 0 0 0 0 -16 63")},
		{"float4_one", "real", "'1'::real", fixture.NodeTreeIntDatum(700, 4, "0 0 -128 63 0 0 0 0")},
		{"float4_negative", "real", "'-1'::real", fixture.NodeTreeIntDatum(700, 4, "0 0 -128 -65 -1 -1 -1 -1")},
		{"bit", "bit", "B'1'", "{FUNCEXPR :funcid 1685 :funcresulttype 1560 :funcretset false :funcvariadic false :funcformat 2 :funccollid 0 :inputcollid 0 :args ({CONST :consttype 1560 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 9 [ 36 0 0 0 1 0 0 0 -128 ]} " + fixture.NodeTreeIntOne + " " + fixture.NodeTreeIntDatum(16, 1, "0 0 0 0 0 0 0 0") + ") :location -1}"},
		{"bytea", "bytea", "'\\x80'::bytea", "{CONST :consttype 17 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 5 [ 20 0 0 0 -128 ]}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					nodeTreeExec(t, p, b, "CREATE TABLE nte_scalar(v "+tc.typ+" DEFAULT "+tc.expression+")")
					fixture.NodeTreeRoutes(t, p, b, nodeTreeAttributeQuery("v"), tc.payload, nil, "")
				})
			}
		})
	}
}

func TestReferenceNodeTreeExactRepresentationConstraints(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE TABLE nte_check(v integer CONSTRAINT nte_check_positive CHECK(v>1))", "CREATE DOMAIN nte_domain AS integer DEFAULT 1 CONSTRAINT nte_domain_positive CHECK(VALUE>1)")
			column := fixture.NodeTreeIntOp(521, 16, fixture.NodeTreeVar(1, 1, 23, 0), fixture.NodeTreeIntOne)
			domain := fixture.NodeTreeIntOp(521, 16, "{COERCETODOMAINVALUE :typeId 23 :typeMod -1 :collation 0 :location -1}", fixture.NodeTreeIntOne)
			fixture.NodeTreeRoutes(t, p, b, "SELECT conbin FROM pg_constraint WHERE conname='nte_check_positive'", column, nil, "")
			fixture.NodeTreeRoutes(t, p, b, "SELECT conbin FROM pg_constraint WHERE conname='nte_domain_positive'", domain, nil, "")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_check VALUES(2)", 1))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT pg_get_constraintdef(oid) AS definition FROM pg_constraint WHERE conname='nte_check_positive'", []string{"definition"}, []string{"TEXT"}, [][]any{{"CHECK ((v > 1))"}}))
		})
	}
}

func TestReferenceNodeTreeExactRepresentationTypes(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE DOMAIN nte_default AS integer DEFAULT 1", "CREATE DOMAIN nte_absent AS integer")
			fixture.NodeTreeRoutes(t, p, b, "SELECT typdefaultbin FROM pg_type WHERE typname='nte_default'", fixture.NodeTreeIntOne, nil, "")
			fixture.NodeTreeRoutes(t, p, b, "SELECT typdefaultbin FROM pg_type WHERE oid='information_schema.time_stamp'::regtype", fixture.NodeTreeTimestamp, nil, "")
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT typdefaultbin FROM pg_type WHERE typname='nte_absent'", nil)
		})
	}
}

func TestReferenceNodeTreeExactRepresentationStatistics(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE TABLE nte_stats(a integer,b integer)", "CREATE STATISTICS nte_expr_stats ON (a+1),(b+1) FROM nte_stats", "CREATE STATISTICS nte_column_stats ON a,b FROM nte_stats")
			first := fixture.NodeTreeIntOp(551, 23, fixture.NodeTreeVar(1, 1, 23, 0), fixture.NodeTreeIntOne)
			second := fixture.NodeTreeIntOp(551, 23, fixture.NodeTreeVar(1, 2, 23, 0), fixture.NodeTreeIntOne)
			fixture.NodeTreeRoutes(t, p, b, "SELECT stxexprs FROM pg_statistic_ext WHERE stxname='nte_expr_stats'", "("+first+" "+second+")", nil, "")
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT stxexprs FROM pg_statistic_ext WHERE stxname='nte_column_stats'", nil)
		})
	}
}

func TestReferenceNodeTreeExactRepresentationRoutines(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b, "CREATE FUNCTION nte_default(v integer DEFAULT 1) RETURNS integer RETURN v", "CREATE FUNCTION nte_return() RETURNS integer RETURN 1", "CREATE FUNCTION nte_quoted() RETURNS integer LANGUAGE SQL AS 'SELECT 1'")
			nodeTreeExec(t, p, b, "CREATE FUNCTION nte_multiple(a integer,b integer DEFAULT 1,c text DEFAULT 'é') RETURNS integer RETURN a+b", "CREATE FUNCTION nte_pl() RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN 1; END$$")
			fixture.NodeTreeRoutes(t, p, b, "SELECT proargdefaults FROM pg_proc WHERE proname='nte_default'", "("+fixture.NodeTreeIntOne+")", nil, "")
			fixture.NodeTreeRoutes(t, p, b, "SELECT prosqlbody FROM pg_proc WHERE proname='nte_return'", fixture.NodeTreeReturn(fixture.NodeTreeIntOne), nil, "")
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT prosqlbody FROM pg_proc WHERE proname='nte_quoted'", nil)
			fixture.NodeTreeRoutes(t, p, b, "SELECT proargdefaults FROM pg_proc WHERE proname='nte_multiple'", "("+fixture.NodeTreeIntOne+" "+fixture.NodeTreeTextEAcute+")", nil, "")
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT proargdefaults FROM pg_proc WHERE proname='nte_return'", nil)
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT prosqlbody FROM pg_proc WHERE proname='nte_pl'", nil)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT nte_default() AS v,nte_return() AS r,nte_quoted() AS q", []string{"v", "r", "q"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(1), int64(1)}}))
		})
	}
}
