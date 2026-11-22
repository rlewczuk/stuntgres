package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePGIndexPartitionedCreate(t *testing.T) {
	pgIndexBoth := func(run func(fixture.Step), s fixture.Step) {
		run(s)
		run(fixture.Prepared(s))
	}
	pgIndexLogical := func(name string, rows [][]any) fixture.Step {
		return fixture.Select(`SELECT i.indexrelid=c.oid AS same_index,i.indrelid=p.oid AS same_parent,i.indnatts,i.indnkeyatts,i.indisunique,i.indnullsnotdistinct,i.indisprimary,i.indisexclusion,i.indimmediate,i.indisclustered,i.indisvalid,i.indcheckxmin,i.indisready,i.indislive,i.indisreplident,i.indkey::text,i.indcollation::text,i.indclass::text,i.indoption::text,pg_get_expr(i.indexprs,i.indrelid) AS expressions,pg_get_expr(i.indpred,i.indrelid) AS predicate FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class c ON c.oid=i.indexrelid JOIN pg_catalog.pg_class p ON p.oid=i.indrelid JOIN pg_catalog.pg_namespace ns ON ns.oid=c.relnamespace WHERE ns.nspname='public' AND c.relname=$1`,
			[]string{"same_index", "same_parent", "indnatts", "indnkeyatts", "indisunique", "indnullsnotdistinct", "indisprimary", "indisexclusion", "indimmediate", "indisclustered", "indisvalid", "indcheckxmin", "indisready", "indislive", "indisreplident", "indkey", "indcollation", "indclass", "indoption", "expressions", "predicate"},
			[]string{"BOOL", "BOOL", "INT2", "INT2", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"}, rows, name)
	}
	pgIndexOrdinary := func(natts, keys int64, key, coll, class, option string, expressions, predicate any) []any {
		return []any{true, true, natts, keys, false, false, false, false, true, false, true, false, true, true, false, key, coll, class, option, expressions, predicate}
	}
	absentName := func(name string) fixture.Step {
		return fixture.Select("SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname=$1", []string{"relname"}, []string{"NAME"}, nil, name)
	}
	for _, prepared := range []bool{false, true} {
		route := "direct"; if prepared { route = "prepared" }
		t.Run(route, func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				a, peer := fixture.LockConnections(t, p.Ctx, b.DB)
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, a, b.Recorder, s) }
				other := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, peer, b.Recorder, s) }
				ddl := func(q string, n int64) { s := fixture.Exec(q, n); s.Prepared = prepared; run(s) }
				id := func(name string) int64 {
					var oid int64
					if err := a.QueryRowContext(p.Ctx, "SELECT ('public.' || $1)::regclass::oid::bigint", name).Scan(&oid); err != nil || oid <= 0 { t.Fatal(name, oid, err) }
					return oid
				}
				ddl("CREATE TABLE pgi_plain(k integer,v integer,payload text) PARTITION BY RANGE(k)", 0)
				ddl("CREATE TABLE pgi_plain_a PARTITION OF pgi_plain FOR VALUES FROM(0) TO(10)", 0)
				ddl("INSERT INTO pgi_plain VALUES(1,7,'a'),(2,7,'dup'),(3,NULL,'null')", 3)
				ddl("CREATE INDEX pgi_plain_ix ON pgi_plain(v)", 0)
				ddl("CREATE INDEX pgi_plain_hash ON pgi_plain USING hash(k)", 0)
				columns := []string{"indexrelid", "indrelid", "indnatts", "indnkeyatts", "indisunique", "indnullsnotdistinct", "indisprimary", "indisexclusion", "indimmediate", "indisclustered", "indisvalid", "indcheckxmin", "indisready", "indislive", "indisreplident", "indkey", "indcollation", "indclass", "indoption", "indexprs", "indpred"}
				types := []string{"OID", "OID", "INT2", "INT2", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "INT2VECTOR", "OIDVECTOR", "OIDVECTOR", "INT2VECTOR", "PG_NODE_TREE", "PG_NODE_TREE"}
				schema := fixture.Select("SELECT * FROM pg_catalog.pg_index WHERE FALSE", columns, types, nil)
				schema.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
					types, err := rows.ColumnTypes()
					if err != nil {
						t.Fatal(err)
					}
					for i, typ := range types {
						nullable, known := typ.Nullable()
						if b.PG {
							if known {
								t.Fatalf("pq column %s unexpectedly knows nullability", typ.Name())
							}
						} else if !known || nullable != (i >= 19) {
							t.Fatalf("column %s nullable=%v known=%v", typ.Name(), nullable, known)
						}
					}
				}
				pgIndexBoth(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }, schema)
				names := []string{"pgi_plain_ix", "pgi_plain_a_v_idx"}
				tables := []string{"pgi_plain", "pgi_plain_a"}
				defs := []string{"CREATE INDEX pgi_plain_ix ON ONLY public.pgi_plain USING btree (v)", "CREATE INDEX pgi_plain_a_v_idx ON public.pgi_plain_a USING btree (v)"}
				oids, tableIDs := []int64{id(names[0]), id(names[1])}, []int64{id(tables[0]), id(tables[1])}
				if oids[0] == oids[1] { t.Fatal("parent and leaf index share identity", oids) }
				checkIndex := func(exec func(fixture.Step), i int) {
					key, kind := "2", "i"; if i == 0 { kind = "I" }; if i == 3 { key = "3" }
					pgIndexBoth(exec, pgIndexLogical(names[i], [][]any{pgIndexOrdinary(1,1,key,"0","1978","0",nil,nil)}))
					pgIndexBoth(exec, fixture.Select("SELECT c.relkind,i.indexrelid=$1::oid AS index_id,i.indrelid=$2::oid AS table_id,pg_get_indexdef(i.indexrelid) AS definition FROM pg_class c JOIN pg_index i ON i.indexrelid=c.oid WHERE c.oid=$1::oid", []string{"relkind","index_id","table_id","definition"}, []string{"CHAR","BOOL","BOOL","TEXT"}, [][]any{{kind,true,true,defs[i]}}, oids[i],tableIDs[i]))
					pgIndexBoth(exec, fixture.Select("SELECT schemaname,tablename,indexname,tablespace,indexdef FROM pg_indexes WHERE schemaname='public' AND indexname=$1", []string{"schemaname","tablename","indexname","tablespace","indexdef"}, []string{"NAME","NAME","NAME","NAME","TEXT"}, [][]any{{"public",tables[i],names[i],nil,defs[i]}}, names[i]))
					pgIndexBoth(exec, fixture.Select("SELECT indkey,indcollation,indclass,indoption,array_lower(indkey,1) AS lower,array_length(indkey,1) AS length FROM pg_index WHERE indexrelid=$1::oid", []string{"indkey","indcollation","indclass","indoption","lower","length"}, []string{"INT2VECTOR","OIDVECTOR","OIDVECTOR","INT2VECTOR","INT4","INT4"}, [][]any{{key,"0","1978","0",int64(0),int64(1)}}, oids[i]))
				}
				edges := func(present bool) fixture.Step {
					var rows [][]any
					if present { for i := 1; i < len(names); i++ { rows = append(rows, []any{oids[i],oids[0],int64(1),false}) } }
					s := fixture.Select("SELECT inhrelid::bigint,inhparent::bigint,inhseqno,inhdetachpending FROM pg_inherits WHERE inhparent=$1::oid", []string{"inhrelid","inhparent","inhseqno","inhdetachpending"}, []string{"INT8","INT8","INT4","BOOL"}, rows, oids[0]); s.Bag = true; return s
				}
				checkTree := func(exec func(fixture.Step)) { for i := range names { checkIndex(exec, i) }; pgIndexBoth(exec, edges(true)) }
				checkTree(run)
				if !b.PG {
					snapshot := fixture.CheckDump(t, p)
					for _, restore := range []bool{false, true} {
						if restore {
							if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
								t.Fatal(err)
							}
							fixture.CheckRoundtrip(t, p, snapshot)
							for i := range names {
								oids[i], tableIDs[i] = id(names[i]), id(tables[i])
							}
						}
						for _, q := range []string{
							`CREATE INDEX "pgi_public" ON ONLY "public"."pgi_plain" USING btree("v")`,
							`CREATE INDEX "pgi_public" ON ONLY "public"."pgi_plain" USING hash("k")`,
							`ALTER INDEX "public"."pgi_plain_ix" ATTACH PARTITION "public"."pgi_plain_a_v_idx"`,
							`ALTER INDEX "public"."pgi_plain_hash" ATTACH PARTITION "public"."pgi_plain_a_k_idx"`,
						} {
							s := fixture.ImplicitError(q, fixture.ControlsReferenceDiagnostic("0A000", "partitioned indexes are unsupported"))
							s.ErrorStage = "execute"
							pgIndexBoth(run, s)
						}
						checkTree(run)
						pgIndexBoth(run, absentName("pgi_public"))
					}
				}
				ddl("CREATE TABLE pgi_plain_b PARTITION OF pgi_plain FOR VALUES FROM(10) TO(20)", 0)
				ddl("INSERT INTO pgi_plain VALUES(11,7,'b')", 1)
				names = append(names, "pgi_plain_b_v_idx"); tables = append(tables, "pgi_plain_b")
				defs = append(defs, "CREATE INDEX pgi_plain_b_v_idx ON public.pgi_plain_b USING btree (v)")
				oids = append(oids, id(names[2])); tableIDs = append(tableIDs, id(tables[2]))
				checkTree(run)
				ddl("CREATE TABLE pgi_plain_c(payload text,k integer,v integer)", 0)
				ddl("INSERT INTO pgi_plain_c VALUES('c',21,7)", 1)
				ddl("CREATE INDEX pgi_plain_adopted ON pgi_plain_c(v)", 0)
				adopted := id("pgi_plain_adopted")
				ddl("ALTER TABLE pgi_plain ATTACH PARTITION pgi_plain_c FOR VALUES FROM(20) TO(30)", 0)
				names = append(names, "pgi_plain_adopted"); tables = append(tables, "pgi_plain_c")
				defs = append(defs, "CREATE INDEX pgi_plain_adopted ON public.pgi_plain_c USING btree (v)")
				oids = append(oids, adopted); tableIDs = append(tableIDs, id(tables[3]))
				seen := make(map[int64]bool)
				for _, oid := range append(append([]int64{},oids...),tableIDs...) { if seen[oid] { t.Fatal("distinct relation identities",oid) }; seen[oid] = true }
				checkTree(run)
				adoption := fixture.Select("SELECT indexrelid::bigint FROM pg_index WHERE indrelid=$1::oid", []string{"indexrelid"}, []string{"INT8"}, [][]any{{adopted},{id("pgi_plain_c_k_idx")}}, tableIDs[3])
				adoption.Bag = true
				pgIndexBoth(run, adoption)
				data := fixture.Select("SELECT k,v,payload FROM pgi_plain ORDER BY k", []string{"k","v","payload"}, []string{"INT4","INT4","TEXT"}, [][]any{{int64(1),int64(7),"a"},{int64(2),int64(7),"dup"},{int64(3),nil,"null"},{int64(11),int64(7),"b"},{int64(21),int64(7),"c"}})
				pgIndexBoth(run, data)
				pgIndexBoth(run, fixture.Select("SELECT payload FROM pgi_plain_a WHERE v=$1 ORDER BY payload", []string{"payload"}, []string{"TEXT"}, [][]any{{"a"},{"dup"}}, 7))
				pgIndexBoth(run, fixture.Select("SELECT payload FROM pgi_plain_c WHERE v=$1", []string{"payload"}, []string{"TEXT"}, [][]any{{"c"}}, 7))
				hashID, hashChild := id("pgi_plain_hash"), id("pgi_plain_c_k_idx")
				hashTree := fixture.Select("SELECT c.relname,c.relkind,i.indkey::text,i.indisunique,i.indisvalid,i.indisready,i.indislive FROM pg_class c JOIN pg_index i ON i.indexrelid=c.oid WHERE c.oid=$1::oid OR c.oid IN (SELECT inhrelid FROM pg_inherits WHERE inhparent=$1::oid) ORDER BY c.relname", []string{"relname","relkind","indkey","indisunique","indisvalid","indisready","indislive"}, []string{"NAME","CHAR","TEXT","BOOL","BOOL","BOOL","BOOL"}, [][]any{{"pgi_plain_a_k_idx","i","1",false,true,true,true},{"pgi_plain_b_k_idx","i","1",false,true,true,true},{"pgi_plain_c_k_idx","i","2",false,true,true,true},{"pgi_plain_hash","I","1",false,true,true,true}}, hashID)
				pgIndexBoth(run, fixture.Select("SELECT i.indrelid=$1::oid AS table_id,h.inhparent=$2::oid AS parent,h.inhseqno,h.inhdetachpending FROM pg_index i JOIN pg_inherits h ON h.inhrelid=i.indexrelid WHERE i.indexrelid=$3::oid", []string{"table_id","parent","inhseqno","inhdetachpending"}, []string{"BOOL","BOOL","INT4","BOOL"}, [][]any{{true,true,int64(1),false}}, tableIDs[3],hashID,hashChild))
				for _, q := range []string{"SET enable_seqscan=off","SET enable_bitmapscan=off","SET enable_indexonlyscan=off"} { run(fixture.Exec(q, 0)) }
				defer func() { for _, q := range []string{"RESET enable_seqscan","RESET enable_bitmapscan","RESET enable_indexonlyscan"} { _, _ = a.ExecContext(context.Background(), q) } }()
				hashAccess := func() {
					pgIndexBoth(run, hashTree)
					for _, prep := range []bool{false,true} {
						q := "EXPLAIN (COSTS OFF) SELECT payload FROM pgi_plain_c WHERE k=$1"
						var rows *sql.Rows; var err error
						if prep {
							stmt, e := a.PrepareContext(p.Ctx, q); if e != nil { t.Fatal(e) }
							rows, err = stmt.QueryContext(p.Ctx, 21); if err != nil { stmt.Close(); t.Fatal(err) }
							defer stmt.Close()
						} else { rows, err = a.QueryContext(p.Ctx, q, 21); if err != nil { t.Fatal(err) } }
						var lines []string
						for rows.Next() { var line string; if err := rows.Scan(&line); err != nil { rows.Close(); t.Fatal(err) }; lines = append(lines,line) }
						err = rows.Err(); rows.Close(); if err != nil { t.Fatal(err) }
						plan := strings.Join(lines,"\n")
						if b.PG {
							if !strings.Contains(plan,"Index Scan using pgi_plain_c_k_idx on pgi_plain_c") || !strings.Contains(plan,"Index Cond: (k = 21)") { t.Fatal("physical hash plan",plan) }
						} else if !strings.Contains(plan,"Access Method: Hash Candidates") || strings.Contains(plan,"Access Method: Full Scan") { t.Fatal("native hash plan",plan) }
					}
					pgIndexBoth(run, fixture.Select("SELECT payload FROM pgi_plain_c WHERE k=$1", []string{"payload"}, []string{"TEXT"}, [][]any{{"c"}}, 21))
				}
				hashAccess()
				inventory := fixture.Select("SELECT oid::bigint FROM pg_class WHERE oid IN ($1::oid,$2::oid,$3::oid,$4::oid)", []string{"oid"}, []string{"INT8"}, [][]any{{oids[0]},{oids[1]},{oids[2]},{oids[3]}}, oids[0],oids[1],oids[2],oids[3]); inventory.Bag = true
				noTree := func(exec func(fixture.Step)) {
					empty := inventory; empty.Rows = nil; pgIndexBoth(exec, empty)
					for _, name := range names { pgIndexBoth(exec, pgIndexLogical(name,nil)) }
					pgIndexBoth(exec, fixture.Select("SELECT indexrelid::bigint FROM pg_index WHERE indexrelid IN ($1::oid,$2::oid,$3::oid,$4::oid)", []string{"indexrelid"}, []string{"INT8"}, nil, oids[0],oids[1],oids[2],oids[3]))
					pgIndexBoth(exec, edges(false))
				}
				run(fixture.Exec("BEGIN",0)); run(fixture.Exec("SAVEPOINT mark",0)); ddl("DROP INDEX pgi_plain_ix",0)
				noTree(run)
				// Deparsing opens indexes; inspect only unlocked catalog rows on the peer during DROP.
				for i := range names { key := "2"; if i == 3 { key = "3" }; pgIndexBoth(other,pgIndexLogical(names[i],[][]any{pgIndexOrdinary(1,1,key,"0","1978","0",nil,nil)})) }
				pgIndexBoth(other,edges(true)); pgIndexBoth(other,inventory)
				run(fixture.Exec("ROLLBACK TO mark",0)); checkTree(run); checkTree(other); pgIndexBoth(run,inventory)
				run(fixture.Exec("COMMIT",0))
				drop := fixture.Exec("DROP INDEX pgi_plain_ix",0); drop.Prepared = !prepared; run(drop)
				noTree(run); noTree(other)
				for i, name := range tables { pgIndexBoth(run, fixture.Select("SELECT oid=$1::oid AS same FROM pg_class WHERE oid=('public.' || $2)::regclass", []string{"same"}, []string{"BOOL"}, [][]any{{true}}, tableIDs[i],name)) }
				pgIndexBoth(run,data); pgIndexBoth(other,data); hashAccess(); pgIndexBoth(other,hashTree)
				for _, method := range []string{"btree","hash"} {
					column := "v"; if method == "hash" { column = "k" }
					concurrent := fixture.ImplicitError("CREATE INDEX CONCURRENTLY pgi_boundary_ix ON pgi_plain USING "+method+"("+column+")", fixture.ControlsReferenceDiagnostic("0A000", `cannot create index on partitioned table "pgi_plain" concurrently`))
					concurrent.Prepared, concurrent.ErrorStage = prepared,"execute"; run(concurrent)
					pgIndexBoth(run, absentName("pgi_boundary_ix"))
					pgIndexBoth(run,hashTree)
					unchanged := fixture.Select("SELECT count(*) AS n FROM pg_index WHERE indrelid IN ($1::oid,$2::oid,$3::oid,$4::oid)", []string{"n"}, []string{"INT8"}, [][]any{{int64(4)}}, tableIDs[0],tableIDs[1],tableIDs[2],tableIDs[3])
					pgIndexBoth(run,unchanged)
					run(fixture.Exec("BEGIN",0))
					only := fixture.Exec("CREATE INDEX pgi_boundary_ix ON ONLY pgi_plain USING "+method+"("+column+")",0)
					if !b.PG { only = fixture.ErrorDiagnostic(only.Query,fixture.ControlsReferenceDiagnostic("0A000","partitioned indexes are unsupported")); only.ErrorStage = "execute" }
					only.Prepared = prepared; run(only)
					if b.PG {
						pgIndexBoth(run, fixture.Select("SELECT c.relkind,i.indisvalid,i.indisready,(SELECT count(*) FROM pg_inherits WHERE inhparent=c.oid) AS children FROM pg_class c JOIN pg_index i ON i.indexrelid=c.oid WHERE c.oid='pgi_boundary_ix'::regclass", []string{"relkind","indisvalid","indisready","children"}, []string{"CHAR","BOOL","BOOL","INT8"}, [][]any{{"I",false,true,int64(0)}}))
					}
					run(fixture.Exec("ROLLBACK",0)); pgIndexBoth(run, absentName("pgi_boundary_ix"))
					pgIndexBoth(run,unchanged)
					run(fixture.Exec("BEGIN",0))
					ddl("CREATE INDEX pgi_boundary_leaf ON pgi_plain_a USING "+method+"("+column+")",0)
					boundaryChild := id("pgi_boundary_leaf")
					scope := ""; if b.PG { scope = "ONLY " }
					ddl("CREATE INDEX pgi_boundary_ix ON "+scope+"pgi_plain USING "+method+"("+column+")",0)
					boundaryParent := id("pgi_boundary_ix")
					run(fixture.Exec("SAVEPOINT attach_mark",0))
					attach := fixture.Exec("ALTER INDEX pgi_boundary_ix ATTACH PARTITION pgi_boundary_leaf",0)
					if !b.PG { attach = fixture.ErrorDiagnostic(attach.Query,fixture.ControlsReferenceDiagnostic("0A000","partitioned indexes are unsupported")); attach.ErrorStage = "execute" }
					attach.Prepared = prepared; run(attach)
					if !b.PG { run(fixture.Exec("ROLLBACK TO attach_mark",0)) }
					pgIndexBoth(run, fixture.Select("SELECT inhseqno,inhdetachpending FROM pg_inherits WHERE inhparent=$1::oid AND inhrelid=$2::oid", []string{"inhseqno","inhdetachpending"}, []string{"INT4","BOOL"}, [][]any{{int64(1),false}}, boundaryParent,boundaryChild))
					children := int64(3); if b.PG { children = 1 }
					pgIndexBoth(run, fixture.Select("SELECT i.indisvalid,(SELECT count(*) FROM pg_inherits WHERE inhparent=i.indexrelid) AS children FROM pg_index i WHERE i.indexrelid=$1::oid", []string{"indisvalid","children"}, []string{"BOOL","INT8"}, [][]any{{!b.PG,children}}, boundaryParent))
					run(fixture.Exec("ROLLBACK",0))
					pgIndexBoth(run, absentName("pgi_boundary_ix")); pgIndexBoth(run, absentName("pgi_boundary_leaf"))
					pgIndexBoth(run,data); pgIndexBoth(run,hashTree)
				}
			})
		})
	}
}

func TestReferencePGIndexPartitionedForeign(t *testing.T) {
	pgIndexBoth := func(run func(fixture.Step), s fixture.Step) {
		run(s)
		run(fixture.Prepared(s))
	}
	for _, prepared := range []bool{false, true} {
		route := "direct"
		if prepared {
			route = "prepared"
		}
		t.Run(route, func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				for _, method := range []string{"btree", "hash"} {
					for _, initial := range []string{"existing", "later", "attached"} {
						t.Run(method+"/"+initial, func(t *testing.T) {
							run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
							ddl := func(q string, n int64) {
								s := fixture.Exec(q, n)
								s.Prepared = prepared
								run(s)
							}
							defer func() {
								ctx, cancel := context.WithTimeout(context.Background(), fixture.ScenarioBudget)
								defer cancel()
								for _, q := range []string{"DROP TABLE IF EXISTS pgi_foreign CASCADE", "DROP FOREIGN DATA WRAPPER IF EXISTS pgi_foreign_fdw CASCADE"} {
									if _, err := b.DB.ExecContext(ctx, q); err != nil {
										t.Error(q, err)
									}
								}
							}()
							ddl("CREATE FOREIGN DATA WRAPPER pgi_foreign_fdw NO HANDLER NO VALIDATOR", 0)
							ddl("CREATE SERVER pgi_foreign_server FOREIGN DATA WRAPPER pgi_foreign_fdw", 0)
							ddl("CREATE TABLE pgi_foreign(k integer,payload text) PARTITION BY RANGE(k)", 0)
							indexRow := func(name, table, kind string) []any {
								only := ""
								if kind == "I" {
									only = "ONLY "
								}
								return []any{name, kind, table, true, true, true, false, true, true, true, "1", "CREATE INDEX " + name + " ON " + only + "public." + table + " USING " + method + " (k)"}
							}
							indexRows := [][]any{indexRow("pgi_foreign_ix", "pgi_foreign", "I")}
							var indexEdges, tableEdges [][]any
							var parentOID int64
							bag := func(s fixture.Step) {
								s.Bag = true
								pgIndexBoth(run, s)
							}
							check := func() {
								bag(fixture.Select("SELECT c.relname,c.relkind,t.relname AS tablename,i.indrelid=('public.' || t.relname)::regclass AS table_id,i.indexrelid=('public.' || c.relname)::regclass AS index_id,(c.relname<>'pgi_foreign_ix' OR c.oid=$1::oid) AS same_parent,i.indisunique,i.indisvalid,i.indisready,i.indislive,i.indkey::text,pg_get_indexdef(c.oid) AS definition FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid WHERE t.relnamespace='public'::regnamespace AND t.relname IN ('pgi_foreign','pgi_foreign_heap','pgi_foreign_mid')",
									[]string{"relname", "relkind", "tablename", "table_id", "index_id", "same_parent", "indisunique", "indisvalid", "indisready", "indislive", "indkey", "definition"}, []string{"NAME", "CHAR", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT"}, indexRows, parentOID))
								bag(fixture.Select("SELECT c.relname,p.relname AS parent,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relnamespace='public'::regnamespace AND p.relname IN ('pgi_foreign_ix','pgi_foreign_mid_k_idx')",
									[]string{"relname", "parent", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "INT4", "BOOL"}, indexEdges))
								bag(fixture.Select("SELECT c.relname,p.relname AS parent,c.relkind,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relnamespace='public'::regnamespace AND p.relname IN ('pgi_foreign','pgi_foreign_mid')",
									[]string{"relname", "parent", "relkind", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "CHAR", "INT4", "BOOL"}, tableEdges))
								pgIndexBoth(run, fixture.Select("SELECT count(*) AS n FROM pg_index i JOIN pg_class c ON c.oid=i.indrelid WHERE c.relnamespace='public'::regnamespace AND c.relname IN ('pgi_foreign_first','pgi_foreign_later','pgi_foreign_attached','pgi_foreign_grandchild')",
									[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
							}
							intermediate := func() {
								ddl("CREATE TABLE pgi_foreign_mid PARTITION OF pgi_foreign FOR VALUES FROM(40) TO(50) PARTITION BY RANGE(k)", 0)
								ddl("CREATE FOREIGN TABLE pgi_foreign_grandchild PARTITION OF pgi_foreign_mid FOR VALUES FROM(40) TO(50) SERVER pgi_foreign_server", 0)
								indexRows = append(indexRows, indexRow("pgi_foreign_mid_k_idx", "pgi_foreign_mid", "I"))
								indexEdges = append(indexEdges, []any{"pgi_foreign_mid_k_idx", "pgi_foreign_ix", int64(1), false})
								tableEdges = append(tableEdges, []any{"pgi_foreign_mid", "pgi_foreign", "p", int64(1), false}, []any{"pgi_foreign_grandchild", "pgi_foreign_mid", "f", int64(1), false})
							}
							first := "CREATE FOREIGN TABLE pgi_foreign_first PARTITION OF pgi_foreign FOR VALUES FROM(0) TO(10) SERVER pgi_foreign_server"
							if initial == "existing" {
								ddl(first, 0)
								tableEdges = append(tableEdges, []any{"pgi_foreign_first", "pgi_foreign", "f", int64(1), false})
								intermediate()
							}
							ddl("CREATE INDEX pgi_foreign_ix ON pgi_foreign USING "+method+"(k)", 0)
							if err := b.DB.QueryRowContext(p.Ctx, "SELECT 'public.pgi_foreign_ix'::regclass::oid::bigint").Scan(&parentOID); err != nil || parentOID <= 0 {
								t.Fatal("partitioned index identity", parentOID, err)
							}
							check()
							if initial != "existing" {
								if initial == "later" {
									ddl(first, 0)
								} else {
									ddl("CREATE FOREIGN TABLE pgi_foreign_first(payload text,k integer) SERVER pgi_foreign_server", 0)
									ddl("ALTER TABLE pgi_foreign ATTACH PARTITION pgi_foreign_first FOR VALUES FROM(0) TO(10)", 0)
								}
								tableEdges = append(tableEdges, []any{"pgi_foreign_first", "pgi_foreign", "f", int64(1), false})
								check()
							}
							ddl("CREATE FOREIGN TABLE pgi_foreign_later PARTITION OF pgi_foreign FOR VALUES FROM(10) TO(20) SERVER pgi_foreign_server", 0)
							tableEdges = append(tableEdges, []any{"pgi_foreign_later", "pgi_foreign", "f", int64(1), false})
							check()
							ddl("CREATE FOREIGN TABLE pgi_foreign_attached(payload text,k integer) SERVER pgi_foreign_server", 0)
							ddl("ALTER TABLE pgi_foreign ATTACH PARTITION pgi_foreign_attached FOR VALUES FROM(20) TO(30)", 0)
							tableEdges = append(tableEdges, []any{"pgi_foreign_attached", "pgi_foreign", "f", int64(1), false})
							check()
							ddl("CREATE TABLE pgi_foreign_heap PARTITION OF pgi_foreign FOR VALUES FROM(30) TO(40)", 0)
							ddl("INSERT INTO pgi_foreign_heap VALUES(31,'one'),(31,'two')", 2)
							indexRows = append(indexRows, indexRow("pgi_foreign_heap_k_idx", "pgi_foreign_heap", "i"))
							indexEdges = append(indexEdges, []any{"pgi_foreign_heap_k_idx", "pgi_foreign_ix", int64(1), false})
							tableEdges = append(tableEdges, []any{"pgi_foreign_heap", "pgi_foreign", "r", int64(1), false})
							check()
							if initial != "existing" {
								intermediate()
								check()
							}
							data := fixture.Select("SELECT k,payload FROM pgi_foreign_heap WHERE k=$1 ORDER BY payload", []string{"k", "payload"}, []string{"INT4", "TEXT"}, [][]any{{int64(31), "one"}, {int64(31), "two"}}, 31)
							pgIndexBoth(run, data)
							ddl("DROP INDEX pgi_foreign_ix", 0)
							indexRows, indexEdges = nil, nil
							check()
							pgIndexBoth(run, data)
						})
					}
				}
			})
		})
	}
}

func TestReferencePGIndexPartitionedReplay(t *testing.T) {
	pgIndexBoth := func(run func(fixture.Step), s fixture.Step) {
		run(s)
		run(fixture.Prepared(s))
	}
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), fixture.ScenarioBudget)
			defer cancel()
			for _, db := range []*sql.DB{p.Native, b.DB} {
				if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS public.pgi_fo,public.pgi_mix,public.pgi_empty CASCADE; DROP FOREIGN DATA WRAPPER IF EXISTS pgi_foreign_fdw CASCADE"); err != nil {
					t.Error(err)
				}
			}
		}()
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		source := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, p.Memory, p.MemoryRecord, s) }
		for _, q := range []string{
			"CREATE FOREIGN DATA WRAPPER pgi_foreign_fdw NO HANDLER NO VALIDATOR", "CREATE SERVER pgi_foreign_server FOREIGN DATA WRAPPER pgi_foreign_fdw",
			"CREATE TABLE pgi_fo(k integer,v integer) PARTITION BY RANGE(k)", "CREATE FOREIGN TABLE pgi_fo_leaf PARTITION OF pgi_fo FOR VALUES FROM(0) TO(10) SERVER pgi_foreign_server",
			"CREATE TABLE pgi_mix(k integer,v integer) PARTITION BY RANGE(k)", "CREATE TABLE pgi_heap PARTITION OF pgi_mix FOR VALUES FROM(0) TO(10)",
			"CREATE TABLE pgi_mid PARTITION OF pgi_mix FOR VALUES FROM(10) TO(20) PARTITION BY RANGE(k)", "CREATE FOREIGN TABLE pgi_mid_leaf PARTITION OF pgi_mid FOR VALUES FROM(10) TO(20) SERVER pgi_foreign_server",
			"CREATE TABLE pgi_empty(k integer,v integer) PARTITION BY RANGE(k)",
		} {
			source(fixture.Exec(q, 0))
		}
		source(fixture.Exec("INSERT INTO pgi_heap VALUES(1,7),(2,7),(3,NULL)", 3))
		var indexRows, edgeRows [][]any
		for _, method := range []string{"btree", "hash"} {
			for _, table := range []string{"pgi_fo", "pgi_mix", "pgi_empty"} {
				source(fixture.Exec("CREATE INDEX "+table+"_"+method+" ON "+table+" USING "+method+"(v)", 0))
			}
			suffix := ""
			if method == "hash" {
				suffix = "1"
			}
			for _, item := range []struct{ name, table, kind, parent string }{
				{"pgi_fo_" + method, "pgi_fo", "I", ""}, {"pgi_mix_" + method, "pgi_mix", "I", ""}, {"pgi_empty_" + method, "pgi_empty", "I", ""},
				{"pgi_heap_v_idx" + suffix, "pgi_heap", "i", "pgi_mix_" + method}, {"pgi_mid_v_idx" + suffix, "pgi_mid", "I", "pgi_mix_" + method},
			} {
				only := ""
				if item.kind == "I" {
					only = "ONLY "
				}
				indexRows = append(indexRows, []any{item.name, item.table, item.kind, method, true, true, true, false, true, true, true, "2", "CREATE INDEX " + item.name + " ON " + only + "public." + item.table + " USING " + method + " (v)"})
				if item.parent != "" {
					edgeRows = append(edgeRows, []any{item.name, item.parent, int64(1), false})
				}
			}
		}
		for _, q := range []string{"CREATE FOREIGN TABLE pgi_later PARTITION OF pgi_mix FOR VALUES FROM(20) TO(30) SERVER pgi_foreign_server", "CREATE FOREIGN TABLE pgi_attached(v integer,k integer) SERVER pgi_foreign_server", "ALTER TABLE pgi_mix ATTACH PARTITION pgi_attached FOR VALUES FROM(30) TO(40)"} {
			source(fixture.Exec(q, 0))
		}
		slices.SortFunc(indexRows, func(a, b []any) int {
			return strings.Compare(a[0].(string), b[0].(string))
		})
		metadata := fixture.Select("SELECT c.relname,t.relname AS tablename,c.relkind,am.amname,i.indexrelid=('public.' || c.relname)::regclass AS index_id,i.indrelid=('public.' || t.relname)::regclass AS table_id,c.relowner=t.relowner AS same_owner,i.indisunique,i.indisvalid,i.indisready,i.indislive,i.indkey::text,pg_get_indexdef(c.oid) AS definition FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_am am ON am.oid=c.relam WHERE t.relnamespace='public'::regnamespace AND t.relname IN ('pgi_fo','pgi_mix','pgi_mid','pgi_heap','pgi_empty') ORDER BY c.relname",
			[]string{"relname", "tablename", "relkind", "amname", "index_id", "table_id", "same_owner", "indisunique", "indisvalid", "indisready", "indislive", "indkey", "definition"}, []string{"NAME", "NAME", "CHAR", "NAME", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT", "TEXT"}, indexRows)
		data := fixture.Select("SELECT k,v FROM pgi_heap ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(7)}, {int64(2), int64(7)}, {int64(3), nil}})
		check := func(run func(fixture.Step)) {
			pgIndexBoth(run, metadata)
			edges := fixture.Select("SELECT c.relname,p.relname AS parent,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relnamespace='public'::regnamespace AND p.relname IN ('pgi_fo_btree','pgi_fo_hash','pgi_mix_btree','pgi_mix_hash','pgi_mid_v_idx','pgi_mid_v_idx1','pgi_empty_btree','pgi_empty_hash')", []string{"relname", "parent", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "INT4", "BOOL"}, edgeRows)
			edges.Bag = true
			pgIndexBoth(run, edges)
			pgIndexBoth(run, fixture.Select("SELECT count(*) AS n FROM pg_index i JOIN pg_class c ON c.oid=i.indrelid WHERE c.relkind='f' AND c.relnamespace='public'::regnamespace", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
			pgIndexBoth(run, fixture.Select("SELECT c.relname,p.relname AS parent FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE c.relkind='f' AND p.relname IN ('pgi_fo','pgi_mix','pgi_mid') ORDER BY c.relname", []string{"relname", "parent"}, []string{"NAME", "NAME"}, [][]any{{"pgi_attached", "pgi_mix"}, {"pgi_fo_leaf", "pgi_fo"}, {"pgi_later", "pgi_mix"}, {"pgi_mid_leaf", "pgi_mid"}}))
			pgIndexBoth(run, data)
			pgIndexBoth(run, fixture.Select("SELECT k FROM pgi_heap WHERE v=$1 ORDER BY k", []string{"k"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(2)}}, 7))
		}
		check(source)
		dump := fixture.CheckDump(t, p)
		stream := string(dump)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		if b.PG {
			if _, err := b.DB.ExecContext(p.Ctx, stream); err != nil {
				t.Fatal("actual native-emitted SQL", err)
			}
			check(run)
			return
		}
		clone := fixture.NewFixture(t, false, true)
		if err := stuntgres.Restore(p.Ctx, clone.Native, strings.NewReader(stream)); err != nil {
			t.Fatal("fresh clone", err)
		}
		check(func(s fixture.Step) { fixture.RunStep(t, p.Ctx, clone.Memory, clone.MemoryRecord, s) })
		owner, _ := fixture.LockConnections(t, p.Ctx, b.DB)
		private := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, owner, b.Recorder, s) }
		private(fixture.Exec("CREATE TEMP TABLE pgi_kept(k integer)", 0))
		private(fixture.Exec("INSERT INTO pgi_kept VALUES(73)", 1))
		private(fixture.Exec("SET application_name='pgi_kept_setting'", 0))
		var tempOID int64
		if err := owner.QueryRowContext(p.Ctx, "SELECT 'pg_temp.pgi_kept'::regclass::oid::bigint").Scan(&tempOID); err != nil || tempOID <= 0 {
			t.Fatal(tempOID, err)
		}
		old, err := b.DB.QueryContext(p.Ctx, metadata.Query)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		fixture.CheckRoundtrip(t, p, dump)
		fixture.RangeConsumeHeld(t, old, metadata)
		check(run)
		q := "SELECT relname,oid::bigint FROM pg_class WHERE relnamespace='public'::regnamespace ORDER BY relname"
		ids, err := b.DB.QueryContext(context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder), q)
		if err != nil {
			t.Fatal(err)
		}
		identities := fixture.Select(q, []string{"relname", "oid"}, []string{"NAME", "INT8"}, fixture.AnyValueConsume(t, ids, b.Recorder, q, []string{"relname", "oid"}, []string{"NAME", "INT8"}))
		temporary := fixture.Select("SELECT 'pg_temp.pgi_kept'::regclass::oid=$1::oid AS same,k,current_setting('application_name') AS setting FROM pg_temp.pgi_kept", []string{"same", "k", "setting"}, []string{"BOOL", "INT4", "TEXT"}, [][]any{{true, int64(73), "pgi_kept_setting"}}, tempOID)
		pgIndexBoth(private, temporary)
		unchanged := func(restore func() error, want error) {
			held, err := b.DB.QueryContext(p.Ctx, metadata.Query)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			if err := restore(); err == nil || want != nil && !errors.Is(err, want) {
				t.Fatal("Restore must fail atomically", err, want)
			}
			fixture.RangeConsumeHeld(t, held, metadata)
			check(run)
			pgIndexBoth(run, identities)
			pgIndexBoth(private, temporary)
		}
		edit := func(input, before, after string) string {
			head, tail, found := strings.Cut(input, before)
			if !found {
				t.Fatal("missing emitted-stream mutation fixture", before)
			}
			return head + after + tail
		}
		heap := `CREATE INDEX "pgi_heap_v_idx" ON "public"."pgi_heap" USING btree ("v" ASC NULLS LAST);`
		attach := `ALTER INDEX "public"."pgi_mix_btree" ATTACH PARTITION "public"."pgi_heap_v_idx";`
		partial := edit(stream, `CREATE FOREIGN TABLE "public"."pgi_mid_leaf" ("k" INTEGER, "v" INTEGER) SERVER "pgi_foreign_server";`, `CREATE TABLE "public"."pgi_mid_leaf" PARTITION OF "public"."pgi_mid" FOR VALUES FROM (10) TO (20);`)
		partial = edit(partial, `ALTER TABLE "public"."pgi_mid" ATTACH PARTITION "public"."pgi_mid_leaf" FOR VALUES FROM (10) TO (20);`, "")
		for _, input := range []string{
			edit(edit(stream, heap, ""), attach, ""), edit(stream, attach, ""), partial,
			edit(stream, attach, `ALTER INDEX "public"."pgi_mix_btree" ATTACH PARTITION "public"."pgi_empty_btree";`),
			edit(stream, heap, `CREATE INDEX "pgi_heap_v_idx" ON "public"."pgi_heap" USING btree ("k" ASC NULLS LAST);`),
			edit(stream, `CREATE FOREIGN TABLE "public"."pgi_attached" ("v" INTEGER, "k" INTEGER)`, `CREATE FOREIGN TABLE "public"."pgi_attached" ("v" TEXT, "k" INTEGER)`),
			stream + "\nCREATE INDEX pgi_bad ON ONLY", stream + "\nALTER INDEX public.pgi_mix_btree SET(fillfactor=9);",
		} {
			unchanged(func() error { return stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(input)) }, nil)
		}
		failure := errors.New("partition index reader failure")
		unchanged(func() error { return stuntgres.Restore(p.Ctx, p.Native, fixture.CatalogControlFailingReader{Err: failure}) }, failure)
		// Cancellation happens while reading input, before staged SQL execution.
		ctx, cancel := context.WithCancel(p.Ctx)
		defer cancel()
		unchanged(func() error { return stuntgres.Restore(ctx, p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel}) }, context.Canceled)
	})
}

func TestReferencePGIndexPartitionedReplayOrdering(t *testing.T) {
	pgIndexBoth := func(run func(fixture.Step), s fixture.Step) {
		run(s)
		run(fixture.Prepared(s))
	}
	for _, prepared := range []bool{false, true} {
		route := "direct"
		if prepared {
			route = "prepared"
		}
		for _, shape := range []string{"default", "inline-default", "gist", "invalid-gist"} {
			t.Run(route+"/"+shape, func(t *testing.T) {
				fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					cleanup := "DROP TABLE IF EXISTS public.pgi_order CASCADE; DROP FOREIGN DATA WRAPPER IF EXISTS pgi_order_fdw CASCADE"
					defer func() {
						ctx, cancel := context.WithTimeout(context.Background(), fixture.ScenarioBudget)
						defer cancel()
						for _, db := range []*sql.DB{p.Native, b.DB} {
							if _, err := db.ExecContext(ctx, cleanup); err != nil {
								t.Error(err)
							}
						}
					}()
					seed := func(t *testing.T, db *sql.DB, recorder *fixture.Recorder) {
						run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, db, recorder, s) }
						ddl := func(q string, n int64) {
							s := fixture.Exec(q, n)
							s.Prepared = prepared
							run(s)
						}
						ddl("CREATE FOREIGN DATA WRAPPER pgi_order_fdw NO HANDLER NO VALIDATOR", 0)
						ddl("CREATE SERVER pgi_order_server FOREIGN DATA WRAPPER pgi_order_fdw", 0)
						columns := "k integer,v integer"
						if strings.Contains(shape, "gist") {
							columns = "k integer,pt point"
						}
						ddl("CREATE TABLE pgi_order("+columns+") PARTITION BY RANGE(k)", 0)
						ddl("CREATE FOREIGN TABLE pgi_order_f PARTITION OF pgi_order FOR VALUES FROM(0) TO(10) SERVER pgi_order_server", 0)
						ddl("CREATE INDEX pgi_order_btree ON pgi_order(k)", 0)
						if strings.Contains(shape, "gist") {
							only := ""
							if shape == "invalid-gist" {
								only = "ONLY "
							}
							ddl("CREATE INDEX pgi_order_gist ON "+only+"pgi_order USING gist(pt)", 0)
							return
						}
						ddl("CREATE INDEX pgi_order_hash ON pgi_order USING hash(k)", 0)
						childColumns := "v integer,k integer"
						if shape == "inline-default" {
							childColumns = "k integer,v integer"
						}
						ddl("CREATE TABLE pgi_order_d("+childColumns+")", 0)
						ddl("INSERT INTO pgi_order_d(v,k) VALUES(71,11),(72,12),(NULL,13)", 3)
						ddl("CREATE INDEX pgi_order_adopt_b ON pgi_order_d(k)", 0)
						ddl("CREATE INDEX pgi_order_adopt_h ON pgi_order_d USING hash(k)", 0)
						var bt, hash int64
						if err := db.QueryRowContext(p.Ctx, "SELECT 'public.pgi_order_adopt_b'::regclass::oid::bigint,'public.pgi_order_adopt_h'::regclass::oid::bigint").Scan(&bt, &hash); err != nil || bt <= 0 || hash <= 0 || bt == hash {
							t.Fatal("independent adopted identities", bt, hash, err)
						}
						ddl("ALTER TABLE pgi_order ATTACH PARTITION pgi_order_d DEFAULT", 0)
						ddl("CREATE INDEX pgi_order_aaa_b ON pgi_order_d(k)", 0)
						ddl("CREATE INDEX pgi_order_aaa_h ON pgi_order_d USING hash(k)", 0)
						ddl("CREATE INDEX pgi_order_btree_second ON pgi_order(k)", 0)
						ddl("CREATE INDEX pgi_order_zzz_b ON pgi_order_d(k)", 0)
						pgIndexBoth(run, fixture.Select("SELECT 'public.pgi_order_adopt_b'::regclass::oid=$1::oid AS btree,'public.pgi_order_adopt_h'::regclass::oid=$2::oid AS hash", []string{"btree", "hash"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}, bt, hash))
					}
					childKey := "2"
					if shape == "inline-default" {
						childKey = "1"
					}
					var indexRows, indexEdges [][]any
					type indexFact struct{ name, table, kind, method, key, column, parent string }
					items := []indexFact{
						{"pgi_order_btree", "pgi_order", "I", "btree", "1", "k", ""},
						{"pgi_order_gist", "pgi_order", "I", "gist", "2", "pt", ""},
					}
					if !strings.Contains(shape, "gist") {
						items = []indexFact{
							{"pgi_order_btree", "pgi_order", "I", "btree", "1", "k", ""},
							{"pgi_order_hash", "pgi_order", "I", "hash", "1", "k", ""},
							{"pgi_order_btree_second", "pgi_order", "I", "btree", "1", "k", ""},
							{"pgi_order_adopt_b", "pgi_order_d", "i", "btree", childKey, "k", "pgi_order_btree"},
							{"pgi_order_adopt_h", "pgi_order_d", "i", "hash", childKey, "k", "pgi_order_hash"},
							{"pgi_order_aaa_b", "pgi_order_d", "i", "btree", childKey, "k", "pgi_order_btree_second"},
							{"pgi_order_aaa_h", "pgi_order_d", "i", "hash", childKey, "k", ""},
							{"pgi_order_zzz_b", "pgi_order_d", "i", "btree", childKey, "k", ""},
						}
					}
					for _, item := range items {
						only := ""
						if item.kind == "I" {
							only = "ONLY "
						}
						indexRows = append(indexRows, []any{item.name, item.table, item.kind, item.method, item.key, true, true, true, false, shape != "invalid-gist" || item.method != "gist", true, true, "CREATE INDEX " + item.name + " ON " + only + "public." + item.table + " USING " + item.method + " (" + item.column + ")"})
						if item.parent != "" {
							indexEdges = append(indexEdges, []any{item.name, item.parent, int64(1), false})
						}
					}
					check := func(t *testing.T, db *sql.DB, recorder *fixture.Recorder) {
						run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, db, recorder, s) }
						metadata := fixture.Select("SELECT c.relname,t.relname AS tablename,c.relkind,am.amname,i.indkey::text,i.indexrelid=('public.' || c.relname)::regclass AS index_id,i.indrelid=('public.' || t.relname)::regclass AS table_id,c.relowner=t.relowner AS same_owner,i.indisunique,i.indisvalid,i.indisready,i.indislive,pg_get_indexdef(c.oid) AS definition FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_am am ON am.oid=c.relam WHERE t.relnamespace='public'::regnamespace AND t.relname IN ('pgi_order','pgi_order_d')", []string{"relname", "tablename", "relkind", "amname", "indkey", "index_id", "table_id", "same_owner", "indisunique", "indisvalid", "indisready", "indislive", "definition"}, []string{"NAME", "NAME", "CHAR", "NAME", "TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"}, indexRows)
						metadata.Bag = true
						pgIndexBoth(run, metadata)
						edges := fixture.Select("SELECT c.relname,p.relname AS parent,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relnamespace='public'::regnamespace AND p.relname IN ('pgi_order_btree','pgi_order_btree_second','pgi_order_hash','pgi_order_gist')", []string{"relname", "parent", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "INT4", "BOOL"}, indexEdges)
						edges.Bag = true
						pgIndexBoth(run, edges)
						members := [][]any{{"pgi_order_f", "f", int64(1), false}}
						if !strings.Contains(shape, "gist") {
							members = append(members, []any{"pgi_order_d", "r", int64(1), false})
							pgIndexBoth(run, fixture.Select("SELECT partdefid='public.pgi_order_d'::regclass AS same_default FROM pg_partitioned_table WHERE partrelid='public.pgi_order'::regclass", []string{"same_default"}, []string{"BOOL"}, [][]any{{true}}))
							pgIndexBoth(run, fixture.Select("SELECT k,v FROM pgi_order_d ORDER BY k", []string{"k", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(11), int64(71)}, {int64(12), int64(72)}, {int64(13), nil}}))
						}
						tables := fixture.Select("SELECT c.relname,c.relkind,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid WHERE h.inhparent='public.pgi_order'::regclass", []string{"relname", "relkind", "inhseqno", "inhdetachpending"}, []string{"NAME", "CHAR", "INT4", "BOOL"}, members)
						tables.Bag = true
						pgIndexBoth(run, tables)
						pgIndexBoth(run, fixture.Select("SELECT count(*) AS n FROM pg_index WHERE indrelid='public.pgi_order_f'::regclass", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
					}
					t.Run("source", func(t *testing.T) {
						seed(t, b.DB, b.Recorder)
						check(t, b.DB, b.Recorder)
					})
					t.Run("replay", func(t *testing.T) {
						if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
							t.Fatal(err)
						}
						seed(t, p.Memory, p.MemoryRecord)
						check(t, p.Memory, p.MemoryRecord)
						dump := fixture.CheckDump(t, p)
						if b.PG {
							for _, q := range []string{cleanup, string(dump)} {
								if _, err := b.DB.ExecContext(p.Ctx, q); err != nil {
									t.Fatal("actual native-emitted replay", err)
								}
							}
						} else {
							clone := fixture.NewFixture(t, false, true)
							if err := stuntgres.Restore(p.Ctx, clone.Native, bytes.NewReader(dump)); err != nil {
								t.Fatal("fresh clone", err)
							}
							check(t, clone.Memory, clone.MemoryRecord)
							if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
								t.Fatal(err)
							}
							fixture.CheckRoundtrip(t, p, dump)
						}
						check(t, b.DB, b.Recorder)
					})
				})
			})
		}
	}
}
