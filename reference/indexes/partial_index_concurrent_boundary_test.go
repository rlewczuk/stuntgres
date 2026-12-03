package reference_test

import (
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePartialIndexConcurrentBoundary(t *testing.T) {
	for _, predicate := range []string{"active", "TRUE", "1=1"} {
		for _, unique := range []bool{false, true} {
			if unique && predicate == "1=1" {
				continue
			}
			for _, held := range []bool{false, true} {
				for _, plain := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/unique=%t/held=%t/plain=%t", predicate, unique, held, plain), func(t *testing.T) {
						partialIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, _ func(fixture.Step)) {
							run := func(s fixture.Step) { s.NonContext = plain; fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
							run(fixture.Exec("CREATE TABLE c(id INT,k INT,active BOOL)", 0))
							run(fixture.Exec("INSERT INTO c VALUES(1,7,FALSE),(2,8,NULL),(3,9,TRUE)", 3))
							prefix := "CREATE INDEX "
							if unique {
								prefix = "CREATE UNIQUE INDEX "
							}
							key := "k"
							if predicate == "1=1" {
								key = "(k)"
							}
							q := prefix + "CONCURRENTLY pc ON c(" + key + ") WHERE " + predicate
							var before string
							if !b.PG && unique {
								before = partialIndexDump(t, p)
							}
							if b.PG || !unique {
								s := fixture.Exec(q, 0)
								s.Prepared = held
								run(s)
								run(fixture.Select(`SELECT i.indisready,i.indisvalid,i.indislive,
									i.indpred IS NOT NULL AS partial,i.indexprs IS NULL AS simple
									FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE c.relname='pc'`,
									[]string{"indisready", "indisvalid", "indislive", "partial", "simple"},
									[]string{"BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
									[][]any{{true, true, true, predicate != "TRUE", true}}))
								if predicate != "1=1" {
									definition := prefix + "pc ON public.c USING btree (k)"
									if predicate == "active" {
										definition += " WHERE active"
									}
									run(fixture.Select("SELECT pg_get_indexdef('pc'::regclass) AS definition", []string{"definition"}, []string{"TEXT"}, [][]any{{definition}}))
								}
								if unique {
									s := fixture.ErrorDiagnostic("INSERT INTO c VALUES(4,9,TRUE)", fixture.UniqueReferenceDuplicate("c", "pc", "Key (k)=(9) already exists."))
									s.Prepared = held
									run(s)
								}
								run(fixture.Exec("DROP INDEX pc", 0))
							} else {
								s := fixture.ErrorDiagnostic(q, fixture.ControlsReferenceDiagnostic("0A000", "partial concurrent indexes are unsupported"))
								s.Prepared, s.ErrorStage = held, "execute"
								run(s)
								run(fixture.Select("SELECT relname FROM pg_class WHERE relname='pc'", []string{"relname"}, []string{"NAME"}, nil))
								if after := partialIndexDump(t, p); after != before {
									t.Fatal("rejected concurrent predicate changed Dump")
								}
							}
							run(fixture.Select("SELECT id,k,active FROM c ORDER BY id", []string{"id", "k", "active"}, []string{"INT4", "INT4", "BOOL"}, [][]any{{int64(1), int64(7), false}, {int64(2), int64(8), nil}, {int64(3), int64(9), true}}))
							// The ordinary partial and nonpartial concurrent paths still work.
							s := fixture.Exec(prefix+"pc ON c(k) WHERE "+predicate, 0)
							s.Prepared = held
							run(s)
							run(fixture.Exec("DROP INDEX pc", 0))
							s = fixture.Exec(prefix+"CONCURRENTLY pc ON c(k)", 0)
							s.Prepared = held
							run(s)
							run(fixture.Exec("DROP INDEX pc", 0))
						})
					})
				}
			}
		}
	}
}
