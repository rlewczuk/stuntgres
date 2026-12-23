package parser

import (
	"reflect"
	"testing"
)

// copySyntaxCases hold a query under every syntax field that can have one;
// TestCopySyntaxFields fails for a field that none of them holds one under.
var copySyntaxCases = []string{
	`CREATE VIEW v AS WITH RECURSIVE a AS (SELECT 1 AS x), b AS (SELECT x FROM a) SEARCH DEPTH FIRST BY x SET s
		CYCLE x SET m TO 'y' DEFAULT 'n' USING p SELECT (SELECT 1), x IN (SELECT 2) FROM b
		JOIN (SELECT 3) q ON EXISTS (SELECT 4) WHERE x = ANY (SELECT 5) GROUP BY ROLLUP (x, (SELECT 6))
		HAVING (SELECT 7) WINDOW w AS (PARTITION BY (SELECT 8) ORDER BY (SELECT 9) ROWS BETWEEN (SELECT 10) PRECEDING
		AND (SELECT 11) FOLLOWING) ORDER BY (SELECT 12) LIMIT (SELECT 13) OFFSET (SELECT 14)`,
	`CREATE MATERIALIZED VIEW v AS SELECT DISTINCT ON ((SELECT 1)) 2 UNION ALL (SELECT 3 ORDER BY (SELECT 4))`,
	`SELECT * FROM (VALUES ((SELECT 1)), (2) ORDER BY (SELECT 3) LIMIT (SELECT 4)) v, generate_series((SELECT 5), 6) g,
		ROWS FROM (generate_series(1, (SELECT 7))) r, unnest(ARRAY(SELECT 8), ARRAY[9]) u,
		t AS s TABLESAMPLE bernoulli ((SELECT 10)) REPEATABLE ((SELECT 11)),
		XMLTABLE('/a' PASSING (SELECT '<a/>'::xml) COLUMNS c int PATH (SELECT 'b') DEFAULT (SELECT 12)) x,
		JSON_TABLE((SELECT '1'::jsonb), '$' PASSING (SELECT 13) AS p COLUMNS (c int PATH '$' DEFAULT (SELECT 14) ON EMPTY)) j,
		((SELECT 15) a CROSS JOIN (SELECT 16) b) AS k`,
	`SELECT CASE (SELECT 1) WHEN 2 THEN (SELECT 3) ELSE (SELECT 4) END, (ARRAY[(SELECT 5)])[(SELECT 6):(SELECT 7)],
		count((SELECT 8) ORDER BY (SELECT 9)) FILTER (WHERE (SELECT true)) OVER (ORDER BY (SELECT 10)),
		JSON_ARRAY(SELECT 11), JSON_OBJECT('a' VALUE (SELECT 12)), JSON_VALUE((SELECT '1'::jsonb), '$' DEFAULT (SELECT 13) ON ERROR),
		ROW((SELECT 14), 1) IN ((SELECT 15), 2), CAST((SELECT 16) AS text) COLLATE "C",
		XMLELEMENT(NAME e, XMLATTRIBUTES((SELECT 17) AS a), (SELECT 18))`,
	`WITH c AS (DELETE FROM t WHERE a = (SELECT 1) RETURNING a)
		INSERT INTO t (a[(SELECT 2)], b) SELECT (SELECT 3), 4 ON CONFLICT (a, ((SELECT 5))) WHERE (SELECT true)
		DO UPDATE SET a[(SELECT 6)] = (SELECT 7), (b, c) = ROW((SELECT 8), 9) WHERE (SELECT false) RETURNING (SELECT 10)`,
	`INSERT INTO t VALUES ((SELECT 1), 2) RETURNING (SELECT 3)`,
	`INSERT INTO t VALUES ((SELECT 1)) ORDER BY (SELECT 2) LIMIT (SELECT 3)`,
	`WITH c AS (SELECT 0) UPDATE t SET a[(SELECT 1)] = (SELECT 2) FROM (SELECT 3) q WHERE (SELECT true) RETURNING (SELECT 4)`,
	`DELETE FROM t USING (SELECT 1) q WHERE EXISTS (SELECT 2) RETURNING (SELECT 3)`,
	`MERGE INTO t USING (SELECT 1) s ON (SELECT true)
		WHEN MATCHED AND (SELECT 2) THEN UPDATE SET a[(SELECT 3)] = (SELECT 4)
		WHEN NOT MATCHED THEN INSERT (a[(SELECT 5)]) VALUES ((SELECT 6)) RETURNING (SELECT 7)`,
	`SELECT (SELECT 1) BETWEEN SYMMETRIC (SELECT 2) AND (SELECT 3)`,
	`SELECT (SELECT 1) = ANY (ARRAY[2]), 3 <> ALL (ARRAY[(SELECT 4)]), (SELECT 5) IS DISTINCT FROM (SELECT 6), (SELECT 7) IN (SELECT 8),
		CASE WHEN (SELECT true) THEN 9 END, COALESCE((SELECT 10), 11), GROUPING((SELECT 12)), nextval((SELECT 's')),
		CAST((SELECT 't') AS regclass), (ROW((SELECT 17))).f1, (SELECT now()) AT TIME ZONE (SELECT 'UTC'),
		(SELECT '1') IS JSON, (SELECT '<a/>'::xml) IS DOCUMENT, XMLPARSE(DOCUMENT (SELECT '<a/>')),
		XMLSERIALIZE(CONTENT (SELECT '<a/>'::xml) AS text), XMLROOT((SELECT '<a/>'::xml), VERSION (SELECT '1.0')),
		JSON_QUERY((SELECT '1'::jsonb), (SELECT '$') PASSING (SELECT 13) AS p DEFAULT (SELECT '2') ON EMPTY),
		f((SELECT 14) ORDER BY (SELECT 15)) FILTER (WHERE (SELECT true)) OVER (ORDER BY (SELECT 16))`,
	`SELECT * FROM regexp_matches((SELECT 'a'), 'a') r,
		XMLTABLE(XMLNAMESPACES((SELECT 'u') AS n), (SELECT '/a') PASSING '<a/>' COLUMNS c int) x,
		JSON_TABLE('1'::jsonb, '$' COLUMNS (NESTED PATH '$' COLUMNS (c int PATH '$' DEFAULT (SELECT 1) ON ERROR))) j`,
	`CREATE VIEW v AS VALUES ((SELECT 1))`,
	`UPDATE t SET (a[(SELECT 1)], b) = (SELECT 2, 3)`,
	`WITH c AS (SELECT 1) DELETE FROM t USING c`,
	`WITH c AS (SELECT 1) MERGE INTO t USING c ON true WHEN MATCHED THEN DELETE`,
}

// The copy is equal to the original and shares no node that binding may write.
func TestCopySyntax(t *testing.T) {
	for _, text := range copySyntaxCases {
		original := copySyntaxParse(t, text)
		copied := CopyStatement(original)
		if !reflect.DeepEqual(copied, original) {
			t.Errorf("copy differs: %s", text)
		}
		before, after := copySyntaxOwned(reflect.ValueOf(original)), copySyntaxOwned(reflect.ValueOf(copied))
		// A node the original holds twice stays one node of the copy.
		if len(before) != len(after) {
			t.Errorf("copy holds %d owned nodes, original %d: %s", len(after), len(before), text)
		}
		for node, kind := range after {
			if _, shared := before[node]; shared {
				t.Errorf("copy shares a %s with the original: %s", kind, text)
			}
		}
	}
}

func copySyntaxParse(t *testing.T, text string) Statement {
	t.Helper()
	statements, err := Parse(text)
	if err != nil || len(statements) != 1 {
		t.Fatalf("parse %d statements, %v: %s", len(statements), err, text)
	}
	return statements[0]
}

// copySyntaxOwned collects the nodes under root that binding may write.
func copySyntaxOwned(root reflect.Value) map[uintptr]string {
	owned, seen := map[uintptr]string{}, map[uintptr]map[reflect.Type]bool{}
	var walk func(reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() || seen[v.Pointer()][v.Type()] {
				return
			}
			if seen[v.Pointer()] == nil {
				seen[v.Pointer()] = map[reflect.Type]bool{}
			}
			seen[v.Pointer()][v.Type()] = true
			switch v.Elem().Type() {
			case reflect.TypeFor[Select](), reflect.TypeFor[Insert](), reflect.TypeFor[Update](), reflect.TypeFor[Delete](),
				reflect.TypeFor[Merge](), reflect.TypeFor[InsertSource](), reflect.TypeFor[CreateView](), reflect.TypeFor[CreateQueryTable]():
				owned[v.Pointer()] = v.Elem().Type().Name()
			}
			walk(v.Elem())
		case reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Struct:
			for i := range v.NumField() {
				walk(v.Field(i))
			}
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		}
	}
	walk(root)
	return owned
}
