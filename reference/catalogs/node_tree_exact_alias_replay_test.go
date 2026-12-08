package reference_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// A numeric reg* literal that names no object is an ordinary stored Const: its
// saved tree survives replay as that number beside genuine object identities.
func TestReferenceNodeTreeExactRepresentationUnownedAliases(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b,
				"CREATE TABLE nte_number_target(v integer)",
				`CREATE TABLE nte_number_source(
					a regclass DEFAULT '4294967295'::regclass,
					b regproc DEFAULT '4294967294'::regproc,
					c regtype DEFAULT '4294967293'::regtype,
					d regnamespace DEFAULT '4294967292'::regnamespace,
					e regclass[] DEFAULT '{4294967291,nte_number_target,NULL,0}'::regclass[],
					f regclass DEFAULT 'nte_number_target'::regclass)`,
				"CREATE TABLE nte_number_saved(k text, v pg_node_tree)",
				"CREATE TYPE nte_number_range AS RANGE(SUBTYPE=regclass)",
				"CREATE TABLE nte_number_range_source(r nte_number_range DEFAULT '[4294967289,4294967290)'::nte_number_range)")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_number_saved SELECT a.attname::text,d.adbin FROM pg_attrdef d JOIN pg_attribute a ON a.attrelid=d.adrelid AND a.attnum=d.adnum WHERE d.adrelid='nte_number_source'::regclass", 6))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_number_saved SELECT 'r',adbin FROM pg_attrdef WHERE adrelid='nte_number_range_source'::regclass", 1))
			nodeTreeExec(t, p, b, "DROP TABLE nte_number_range_source")
			check := func(target fixture.Backend) {
				t.Helper()
				for _, tc := range []struct {
					key, typ, bytes string
				}{
					{"a", "2205", "-1 -1 -1 -1 0 0 0 0"},
					{"b", "24", "-2 -1 -1 -1 0 0 0 0"},
					{"c", "2206", "-3 -1 -1 -1 0 0 0 0"},
					{"d", "4089", "-4 -1 -1 -1 0 0 0 0"},
				} {
					released := fmt.Sprintf("{CONST :consttype %s :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ %s ]}", tc.typ, tc.bytes)
					fixture.NodeTreeRead(t, p, target, target.DB, "SELECT v FROM nte_number_saved WHERE k='"+tc.key+"'", &released)
				}
				rows := [][]any{
					{"a", "'4294967295'::regclass"}, {"b", "'4294967294'::regproc"}, {"c", "'4294967293'::regtype"},
					{"d", "'4294967292'::regnamespace"}, {"e", "'{4294967291,nte_number_target,NULL,-}'::regclass[]"}, {"f", "'nte_number_target'::regclass"},
					{"r", "'[4294967289,4294967290)'::nte_number_range"},
				}
				query := "SELECT k,pg_get_expr(v,0) AS expression FROM nte_number_saved ORDER BY k"
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Prepared(fixture.Select(query, []string{"k", "expression"}, []string{"TEXT", "TEXT"}, rows)))
			}
			check(b)
			if b.PG {
				return
			}
			// Two independent hops: the second proves that the restored value
			// itself still owns the number, not merely its first script.
			source := p.Native
			for hop := range 2 {
				var script bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, source, &script); err != nil {
					t.Fatal("Dump", hop, err)
				}
				connector, err := stuntgres.NewDriver().OpenConnector(fmt.Sprintf("nte_number_destination_%d", hop))
				if err != nil {
					t.Fatal(err)
				}
				raw := sql.OpenDB(connector)
				t.Cleanup(func() { raw.Close() })
				pool, recorder := fixture.RecordedNativePool(t, connector)
				destination := fixture.Backend{Name: "independent_destination", DB: pool, Recorder: recorder}
				nodeTreeExec(t, p, destination, "CREATE TABLE nte_sentinel(v integer)")
				broken := strings.Replace(script.String(), `"nte_number_source"`, `"nte_number_missing"`, 1)
				if broken == script.String() {
					broken += "\nCREATE TABLE nte_bad(v integer,v integer);"
				}
				if err := stuntgres.Restore(p.Ctx, raw, strings.NewReader(broken)); err == nil {
					t.Fatal("malformed staged Restore succeeded")
				}
				fixture.RunStep(t, p.Ctx, pool, recorder, fixture.Select("SELECT count(*) AS n FROM nte_sentinel", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				if err := stuntgres.Restore(p.Ctx, raw, bytes.NewReader(script.Bytes())); err != nil {
					t.Fatal("Restore", hop, err)
				}
				check(destination)
				if hop == 0 {
					// The saved trees outlive their producing owner.
					fixture.RunStep(t, p.Ctx, pool, recorder, fixture.Exec("DROP TABLE nte_number_source", 0))
					check(destination)
				}
				source = raw
			}
		})
	}
}
