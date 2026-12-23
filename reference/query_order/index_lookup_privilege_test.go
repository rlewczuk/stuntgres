package reference_test

import (
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

// Starting a statement needs EXECUTE on the function of its operator, whether
// or not a lookup finds a row to compare.
func TestReferenceIndexLookupPrivilege(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"look_reader"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c := analyzeConn(t, p, b)
			run := func(q string, count int64) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, count))
			}
			run("CREATE TABLE look (id integer PRIMARY KEY, n integer)", 0)
			run("INSERT INTO look VALUES (1, 1), (2, 2)", 2)
			run("CREATE ROLE look_reader", 0)
			run("GRANT USAGE ON SCHEMA public TO look_reader", 0)
			run("GRANT ALL ON look TO look_reader", 0)
			for _, statement := range []string{
				"SELECT n::text FROM look WHERE id = %d",
				"UPDATE look SET n = 3 WHERE id = %d RETURNING n::text",
				"DELETE FROM look WHERE id = %d RETURNING n::text",
			} {
				for key, found := range map[int]int{1: 1, 7: 0} { // A hit and a miss.
					for _, index := range []bool{true, false} {
						for _, revoked := range []bool{false, true} {
							query := fmt.Sprintf(statement, key)
							t.Run(fmt.Sprint(query, " index ", index, " revoked ", revoked), func(t *testing.T) {
								// The rollback also restores the privilege.
								run("BEGIN", 0)
								defer run("ROLLBACK", 0)
								indexLookupPrefer(t, p, b, c, index)
								if index {
									indexLookupUses(t, p, b, c, "look_pkey", query)
								}
								if revoked {
									run("REVOKE EXECUTE ON FUNCTION pg_catalog.int4eq(integer, integer) FROM PUBLIC", 0)
								}
								run("SET LOCAL ROLE look_reader", 0)
								rows, err := indexLookupStrings(p, c, query)
								if !revoked {
									if err != nil || len(rows) != found {
										t.Fatalf("returned %v, %v; want %d rows", rows, err, found)
									}
									return
								}
								if err == nil {
									t.Fatal("no error; returned", rows)
								}
								if got := fixture.ExtractDiagnostic(t, err); got.Code != "42501" || got.Message != "permission denied for function int4eq" {
									t.Fatalf("%+v", got)
								}
							})
						}
					}
				}
			}
		})
	}
}
