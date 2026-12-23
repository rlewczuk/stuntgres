package enginetests

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func storedDefinitionEngine(t *testing.T) *core.Engine {
	t.Helper()
	e := engine.New()
	for _, sql := range []string{
		"CREATE TABLE posts(userid text,createat bigint,day int)",
		"INSERT INTO posts VALUES('a',1,5)",
		"CREATE TABLE events(id int)",
		"CREATE TABLE log(userid text,day int)",
	} {
		enginetest.Run(t, e, sql)
	}
	return e
}

// Binding a stored definition freezes what it resolved, but never into the
// statement the caller holds: that statement may run again.
func TestStoredDefinitionSyntaxUnchanged(t *testing.T) {
	e := storedDefinitionEngine(t)
	for _, tc := range []struct{ sql, code string }{
		{sql: "CREATE VIEW v1 AS SELECT *,-day AS dd FROM posts ORDER BY dd LIMIT 1"},
		{sql: "CREATE VIEW v2 AS SELECT DISTINCT ON (dd) day/4 AS dd,userid FROM posts ORDER BY dd"},
		{sql: "CREATE VIEW v3 AS SELECT day/2 AS zz,count(*) FROM posts GROUP BY zz HAVING count(*) IN (1,'2')"},
		{sql: `CREATE VIEW v4 AS SELECT userid::varchar(3),createat+'1' AS later,day BETWEEN SYMMETRIC (SELECT 1) AND '9' AS near,
			count(*) OVER w FROM posts WHERE day IN (1,'2',3) WINDOW w AS (PARTITION BY userid IN ('a','b') ORDER BY day) LIMIT '10' OFFSET 0`},
		{sql: "CREATE VIEW v5 AS SELECT * FROM (VALUES (1,'a'),('2','b') ORDER BY 1) q(n,s),generate_series(1,'2') g"},
		{sql: `CREATE VIEW v6 AS SELECT j.c,x.n FROM JSON_TABLE(jsonb '[1]','$[*]' COLUMNS (c int PATH '$' DEFAULT '2' ON EMPTY)) j,
			XMLTABLE('/a' PASSING '<a>1</a>' COLUMNS n int PATH '.' DEFAULT '3') x`},
		{sql: "CREATE VIEW v7 AS SELECT * FROM posts TABLESAMPLE bernoulli ('100') REPEATABLE (1)"},
		{sql: `CREATE VIEW v8 AS WITH c AS (SELECT day AS d FROM posts ORDER BY d)
			SELECT (SELECT d FROM c ORDER BY d LIMIT 1) AS f UNION ALL (SELECT day AS x FROM posts ORDER BY x) ORDER BY f`},
		{sql: "CREATE MATERIALIZED VIEW m1 AS SELECT day/2 AS zz,count(*) FROM posts WHERE userid IN ('a','b') GROUP BY zz ORDER BY zz"},
		{sql: `CREATE RULE r1 AS ON INSERT TO events WHERE NEW.id IN (SELECT day AS d FROM posts ORDER BY d)
			DO ALSO INSERT INTO log SELECT userid,day AS d FROM posts ORDER BY d`},
		{sql: `CREATE RULE r2 AS ON UPDATE TO events DO ALSO (
			UPDATE log SET day='1' FROM (SELECT day AS d FROM posts ORDER BY d) q WHERE log.day IN (q.d,'2');
			DELETE FROM log USING (SELECT day AS d FROM posts GROUP BY d) q WHERE log.day=q.d)`},
		{sql: `CREATE RULE r3 AS ON DELETE TO events DO ALSO WITH d AS (DELETE FROM log WHERE day IN (1,'2') RETURNING *)
			INSERT INTO log SELECT userid,day FROM d ORDER BY day`},
		{sql: `CREATE POLICY p1 ON events USING (id=(SELECT day AS d FROM posts ORDER BY d LIMIT 1))
			WITH CHECK (id IN (SELECT day AS d FROM posts GROUP BY d))`},
		{sql: `CREATE FUNCTION f1() RETURNS void LANGUAGE sql BEGIN ATOMIC
			MERGE INTO log USING (SELECT day AS d FROM posts ORDER BY d) s ON log.day=s.d
				WHEN MATCHED THEN UPDATE SET day='1' WHEN NOT MATCHED THEN INSERT VALUES ('x',s.d);
			INSERT INTO log VALUES ('y','2'),('z',3);
			END`},
		{sql: "CREATE FUNCTION f2(n int) RETURNS int LANGUAGE sql RETURN (SELECT day AS d FROM posts WHERE day IN (n,'5') ORDER BY d LIMIT 1)"},
		{sql: "CREATE VIEW v9 AS WITH x AS (DELETE FROM log WHERE day IN (1,'2') RETURNING *) SELECT * FROM x ORDER BY day", code: "0A000"},
		{sql: "CREATE MATERIALIZED VIEW m2 AS WITH x AS (DELETE FROM log WHERE day IN (1,'2') RETURNING *) SELECT * FROM x ORDER BY day", code: "0A000"},
	} {
		written, parsed := enginetest.Statement(t, tc.sql), enginetest.Statement(t, tc.sql)
		result, err := enginetest.Execute(e, context.Background(), written, nil)
		if result.Rows != nil {
			result.Rows.Close()
		}
		var diagnostic *sqlstate.Error
		if tc.code == "" && err != nil || tc.code != "" && (!errors.As(err, &diagnostic) || diagnostic.Code != tc.code) {
			t.Errorf("%s: got %v want code %q", tc.sql, err, tc.code)
		}
		if !reflect.DeepEqual(written, parsed) {
			t.Errorf("binding wrote the caller's statement: %s", tc.sql)
		}
	}
}

// The frozen clauses are in the bound syntax, not in the caller's statement.
func TestStoredDefinitionSyntaxFrozen(t *testing.T) {
	e := storedDefinitionEngine(t)
	const sql = "CREATE VIEW v AS SELECT userid,day AS dd FROM posts ORDER BY dd"
	written, parsed := enginetest.Statement(t, sql), enginetest.Statement(t, sql)
	op, done, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		t.Fatal(err)
	}
	b, err := core.Describe(op.Ctx, e.AnalysisHost(op), written, auth, ids.ObjectRef{}, sqltype.InputEnvironment{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := b.Syntax.(*parser.Select).Order.Keys[0]
	if literal, ok := key.Expr.(parser.LiteralExpr); !ok || literal.Value.Integer != 2 {
		t.Fatalf("bound ORDER BY key got %#v want the output position 2", key.Expr)
	}
	if !reflect.DeepEqual(written, parsed) {
		t.Fatal("binding wrote the caller's statement")
	}
}

// The parser's copy does not walk these JSON_TABLE fields, so a query in one
// must be refused before anything is stored (parser, copySyntaxExempt).
func TestStoredDefinitionSyntaxRefused(t *testing.T) {
	e := storedDefinitionEngine(t)
	for _, tc := range []struct{ sql, code string }{
		{"CREATE VIEW v AS SELECT * FROM JSON_TABLE(jsonb '1',(SELECT '$') COLUMNS (c int)) j", "0A000"},
		{"CREATE VIEW v AS SELECT * FROM JSON_TABLE(jsonb '1','$' COLUMNS (c int) DEFAULT (SELECT 1) ON ERROR) j", "42601"},
	} {
		result, err := enginetest.Execute(e, context.Background(), enginetest.Statement(t, tc.sql), nil)
		if result.Rows != nil {
			result.Rows.Close()
		}
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != tc.code {
			t.Errorf("%s: got %v want code %s", tc.sql, err, tc.code)
		}
	}
}
