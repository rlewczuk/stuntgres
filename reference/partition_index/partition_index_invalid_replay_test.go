package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePGIndexInvalidForeignReplay(t *testing.T) {
	pgIndexBoth := func(run func(fixture.Step), s fixture.Step) {
		run(s)
		run(fixture.Prepared(s))
	}
	for _, prepared := range []bool{false, true} {
		route := "direct"
		if prepared {
			route = "prepared"
		}
		for _, mixed := range []bool{false, true} {
			shape := "foreign"
			if mixed {
				shape = "mixed"
			}
			t.Run(route+"/"+shape, func(t *testing.T) {
				fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					cleanup := "DROP TABLE IF EXISTS public.pgi_invalid CASCADE; DROP FOREIGN DATA WRAPPER IF EXISTS pgi_invalid_fdw CASCADE"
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
						queries := []string{
							"CREATE FOREIGN DATA WRAPPER pgi_invalid_fdw NO HANDLER NO VALIDATOR",
							"CREATE SERVER pgi_invalid_server FOREIGN DATA WRAPPER pgi_invalid_fdw",
							"CREATE TABLE pgi_invalid(k integer,pt point) PARTITION BY RANGE(k)",
							"CREATE FOREIGN TABLE pgi_invalid_f PARTITION OF pgi_invalid FOR VALUES FROM(0) TO(10) SERVER pgi_invalid_server",
							"CREATE INDEX pgi_invalid_b ON pgi_invalid(k)",
							"CREATE INDEX pgi_invalid_g ON ONLY pgi_invalid USING gist(pt)",
						}
						if mixed {
							queries = append(queries, "CREATE TABLE pgi_invalid_h PARTITION OF pgi_invalid FOR VALUES FROM(10) TO(20)", "INSERT INTO pgi_invalid_h VALUES(11,point(11,71)),(12,point(12,72)),(13,NULL)")
						}
						for _, q := range queries {
							n := int64(0)
							if q[0] == 'I' {
								n = 3
							}
							s := fixture.Exec(q, n)
							s.Prepared = prepared
							fixture.RunStep(t, p.Ctx, db, recorder, s)
						}
					}
					check := func(t *testing.T, db *sql.DB, recorder *fixture.Recorder) {
						run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, db, recorder, s) }
						rows := [][]any{
							{"pgi_invalid_b", "pgi_invalid", "I", "btree", "1", true, true, true, false, true, true, true, "CREATE INDEX pgi_invalid_b ON ONLY public.pgi_invalid USING btree (k)"},
							{"pgi_invalid_g", "pgi_invalid", "I", "gist", "2", true, true, true, false, false, true, true, "CREATE INDEX pgi_invalid_g ON ONLY public.pgi_invalid USING gist (pt)"},
						}
						members := [][]any{{"pgi_invalid_f", "f", int64(1), false}}
						var edges [][]any
						if mixed {
							rows = append(rows,
								[]any{"pgi_invalid_h_k_idx", "pgi_invalid_h", "i", "btree", "1", true, true, true, false, true, true, true, "CREATE INDEX pgi_invalid_h_k_idx ON public.pgi_invalid_h USING btree (k)"},
								[]any{"pgi_invalid_h_pt_idx", "pgi_invalid_h", "i", "gist", "2", true, true, true, false, true, true, true, "CREATE INDEX pgi_invalid_h_pt_idx ON public.pgi_invalid_h USING gist (pt)"})
							members = append(members, []any{"pgi_invalid_h", "r", int64(1), false})
							edges = [][]any{{"pgi_invalid_h_k_idx", "pgi_invalid_b", int64(1), false}, {"pgi_invalid_h_pt_idx", "pgi_invalid_g", int64(1), false}}
							pgIndexBoth(run, fixture.Select("SELECT k,pt::text FROM pgi_invalid_h ORDER BY k", []string{"k", "pt"}, []string{"INT4", "TEXT"}, [][]any{{int64(11), "(11,71)"}, {int64(12), "(12,72)"}, {int64(13), nil}}))
						}
						metadata := fixture.Select("SELECT c.relname,t.relname,c.relkind,am.amname,i.indkey::text,i.indexrelid=('public.' || c.relname)::regclass AS index_id,i.indrelid=('public.' || t.relname)::regclass AS table_id,c.relowner=t.relowner AS same_owner,i.indisunique,i.indisvalid,i.indisready,i.indislive,pg_get_indexdef(c.oid) AS definition FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_am am ON am.oid=c.relam WHERE t.relname IN ('pgi_invalid','pgi_invalid_h')", []string{"relname", "relname", "relkind", "amname", "indkey", "index_id", "table_id", "same_owner", "indisunique", "indisvalid", "indisready", "indislive", "definition"}, []string{"NAME", "NAME", "CHAR", "NAME", "TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"}, rows)
						metadata.Bag = true
						pgIndexBoth(run, metadata)
						links := fixture.Select("SELECT c.relname,p.relname,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relname IN ('pgi_invalid_b','pgi_invalid_g')", []string{"relname", "relname", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "INT4", "BOOL"}, edges)
						links.Bag = true
						pgIndexBoth(run, links)
						tables := fixture.Select("SELECT c.relname,c.relkind,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid WHERE h.inhparent='pgi_invalid'::regclass", []string{"relname", "relkind", "inhseqno", "inhdetachpending"}, []string{"NAME", "CHAR", "INT4", "BOOL"}, members)
						tables.Bag = true
						pgIndexBoth(run, tables)
						pgIndexBoth(run, fixture.Select("SELECT count(*) AS n FROM pg_index WHERE indrelid='pgi_invalid_f'::regclass", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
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
									t.Fatal("actual emitted replay", err)
								}
							}
						} else {
							clone := fixture.NewFixture(t, false, true)
							if err := stuntgres.Restore(p.Ctx, clone.Native, bytes.NewReader(dump)); err != nil {
								t.Fatal(err)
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

func TestMain(m *testing.M) { os.Exit(fixture.Main(m)) }

func TestReferencePGIndexEmptyInvalidSiblingReplay(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		route := "direct"
		if prepared {
			route = "prepared"
		}
		for _, method := range []string{"btree", "hash"} {
			for _, shape := range []string{"plain", "dependency", "independent", "reverse", "interleaved"} {
				suffix := ""
				if shape != "plain" {
					suffix = "_" + shape
				}
				t.Run(route+"/"+method+suffix, func(t *testing.T) {
					fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
						cleanup := "DROP TABLE IF EXISTS public.pgi_gap CASCADE"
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
							queries := []string{
								"CREATE TABLE pgi_gap(k integer) PARTITION BY RANGE(k)",
								"CREATE TABLE pgi_gap_h PARTITION OF pgi_gap FOR VALUES FROM(0) TO(10)",
							}
							switch shape {
							case "reverse":
								queries = append(queries, "CREATE UNIQUE INDEX pgi_gap_u ON ONLY pgi_gap(k)", "DROP TABLE pgi_gap_h", "CREATE INDEX pgi_gap_b ON pgi_gap USING "+method+"(('public.pgi_gap_u'::regclass IS NOT NULL))")
							case "interleaved":
								queries = append(queries, "CREATE UNIQUE INDEX pgi_gap_v ON ONLY pgi_gap(k)", "DROP TABLE pgi_gap_h", "CREATE INDEX pgi_gap_b ON pgi_gap USING "+method+"(('public.pgi_gap_v'::regclass IS NOT NULL))", "CREATE TABLE pgi_gap_h PARTITION OF pgi_gap FOR VALUES FROM(0) TO(10)", "CREATE UNIQUE INDEX pgi_gap_u ON ONLY pgi_gap(k, ('public.pgi_gap_b'::regclass IS NOT NULL))", "DROP TABLE pgi_gap_h")
							default:
								queries = append(queries, "CREATE INDEX pgi_gap_b ON pgi_gap USING "+method+"(k)")
								if shape == "independent" {
									queries = append(queries, "CREATE INDEX pgi_gap_c ON pgi_gap USING "+method+"(k)")
								}
								key := "k"
								if shape != "plain" {
									key += ", ('public.pgi_gap_b'::regclass IS NOT NULL)"
								}
								queries = append(queries, "CREATE UNIQUE INDEX pgi_gap_u ON ONLY pgi_gap("+key+")")
								if shape == "independent" {
									queries = append(queries, "CREATE UNIQUE INDEX pgi_gap_v ON ONLY pgi_gap(k, ('public.pgi_gap_c'::regclass IS NOT NULL))")
								}
								queries = append(queries, "DROP TABLE pgi_gap_h")
							}
							for _, q := range queries {
								s := fixture.Exec(q, 0)
								s.Prepared = prepared
								fixture.RunStep(t, p.Ctx, db, recorder, s)
							}
						}
						check := func(t *testing.T, db *sql.DB, recorder *fixture.Recorder) {
							type indexFact struct {
								name, method, key, columns string
								unique, valid              bool
							}
							items := []indexFact{{"pgi_gap_b", method, "1", "k", false, true}, {"pgi_gap_u", "btree", "1", "k", true, false}}
							switch shape {
							case "dependency":
								items[1].key, items[1].columns = "1 0", "k, (('pgi_gap_b'::regclass IS NOT NULL))"
							case "independent":
								items = []indexFact{{"pgi_gap_b", method, "1", "k", false, true}, {"pgi_gap_c", method, "1", "k", false, true}, {"pgi_gap_u", "btree", "1 0", "k, (('pgi_gap_b'::regclass IS NOT NULL))", true, false}, {"pgi_gap_v", "btree", "1 0", "k, (('pgi_gap_c'::regclass IS NOT NULL))", true, false}}
							case "reverse":
								items[0].key, items[0].columns = "0", "(('pgi_gap_u'::regclass IS NOT NULL))"
							case "interleaved":
								items[0].key, items[0].columns = "0", "(('pgi_gap_v'::regclass IS NOT NULL))"
								items[1].key, items[1].columns = "1 0", "k, (('pgi_gap_b'::regclass IS NOT NULL))"
								items = append(items, indexFact{"pgi_gap_v", "btree", "1", "k", true, false})
							}
							var rows [][]any
							for _, item := range items {
								unique := ""
								if item.unique {
									unique = "UNIQUE "
								}
								rows = append(rows, []any{item.name, "I", item.method, item.key, true, true, true, item.unique, item.valid, true, true, "CREATE " + unique + "INDEX " + item.name + " ON ONLY public.pgi_gap USING " + item.method + " (" + item.columns + ")"})
							}
							steps := []fixture.Step{
								fixture.Select("SELECT c.relname,c.relkind,am.amname,i.indkey::text,i.indexrelid=('public.' || c.relname)::regclass AS index_id,i.indrelid='public.pgi_gap'::regclass AS table_id,c.relowner=t.relowner AS same_owner,i.indisunique,i.indisvalid,i.indisready,i.indislive,pg_get_indexdef(c.oid) AS definition FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_am am ON am.oid=c.relam WHERE i.indrelid='public.pgi_gap'::regclass ORDER BY c.relname", []string{"relname", "relkind", "amname", "indkey", "index_id", "table_id", "same_owner", "indisunique", "indisvalid", "indisready", "indislive", "definition"}, []string{"NAME", "CHAR", "NAME", "TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"}, rows),
								fixture.Select("SELECT count(*) AS n FROM pg_inherits h JOIN pg_class p ON p.oid=h.inhparent WHERE p.relnamespace='public'::regnamespace AND p.relname IN ('pgi_gap','pgi_gap_b','pgi_gap_c','pgi_gap_u','pgi_gap_v')", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}),
								fixture.Select("SELECT count(*) AS n FROM pgi_gap", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}),
								fixture.Select("SELECT count(*) AS n FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='pgi_gap_h'", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}),
							}
							for _, s := range steps {
								fixture.RunStep(t, p.Ctx, db, recorder, s)
								fixture.RunStep(t, p.Ctx, db, recorder, fixture.Prepared(s))
							}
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
										t.Fatal("actual emitted replay", err)
									}
								}
							} else {
								clone := fixture.NewFixture(t, false, true)
								if err := stuntgres.Restore(p.Ctx, clone.Native, bytes.NewReader(dump)); err != nil {
									t.Fatal(err)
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
}

func TestReferencePGIndexEmptyWindowPrerequisites(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		route := "direct"
		if prepared {
			route = "prepared"
		}
		for _, shape := range []string{"remote", "future", "future_suffix", "future_include", "future_clipped", "future_type", "displaced_array"} {
			methods := []string{"btree", "hash"}
			if shape == "future_include" || shape == "future_clipped" {
				methods = []string{"btree"}
			}
			for _, method := range methods {
				t.Run(route+"/"+method+"_"+shape, func(t *testing.T) {
					fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
						cleanup := "DROP TABLE IF EXISTS public.pgi_gap CASCADE; DROP TABLE IF EXISTS public.pgi_remote CASCADE; DROP TYPE IF EXISTS public.__1_stuntgres_partition_replay CASCADE; DROP TYPE IF EXISTS public._1_stuntgres_partition_replay CASCADE"
						defer func() {
							ctx, cancel := context.WithTimeout(context.Background(), fixture.ScenarioBudget)
							defer cancel()
							for _, db := range []*sql.DB{p.Native, b.DB} {
								if _, err := db.ExecContext(ctx, cleanup); err != nil {
									t.Error(err)
								}
							}
						}()
						key, include, backing := "k", "", "__1_stuntgres_partition_replay_k_idx"
						if shape == "future_type" {
							backing = "__2_stuntgres_partition_replay_k_idx"
						}
						if shape == "future_suffix" {
							backing += "1"
						}
						if shape == "future_include" {
							include, backing = " INCLUDE (v)", "__1_stuntgres_partition_replay_k_v_idx"
						}
						if shape == "future_clipped" {
							key = "abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijk"
							backing = "__1_stuntgres_partition_repla_abcdefghijklmnopqrstuvwxyzabc_idx"
						}
						seed := func(t *testing.T, db *sql.DB, recorder *fixture.Recorder) {
							queries := []string{"CREATE TABLE pgi_gap(" + key + " integer,v integer) PARTITION BY RANGE(" + key + ")", "CREATE TABLE pgi_gap_h PARTITION OF pgi_gap FOR VALUES FROM(0) TO(10)"}
							if shape == "future_type" {
								queries = append(queries, "CREATE TYPE __1_stuntgres_partition_replay AS ENUM ('held')")
							}
							if shape == "displaced_array" {
								queries = append(queries,
									"CREATE INDEX pgi_gap_b ON pgi_gap USING "+method+"(k)",
									"CREATE UNIQUE INDEX pgi_gap_u ON ONLY pgi_gap(k)",
									"DROP TABLE pgi_gap_h",
									"CREATE TYPE public._1_stuntgres_partition_replay AS ENUM ('held')",
									"CREATE TYPE public.__1_stuntgres_partition_replay AS ENUM ('displacer')",
									"DROP TYPE public.__1_stuntgres_partition_replay",
									"CREATE TABLE pgi_gap_h PARTITION OF pgi_gap FOR VALUES FROM(0) TO(10)",
									"CREATE UNIQUE INDEX pgi_gap_v ON ONLY pgi_gap(k, ('public._1_stuntgres_partition_replay'::regtype IS NOT NULL))",
									"DROP TABLE pgi_gap_h",
									"CREATE TABLE pgi_remote(k integer)")
							} else if shape == "remote" {
								queries = append(queries, "CREATE TABLE pgi_remote(k integer) PARTITION BY RANGE(k)", "CREATE TABLE pgi_remote_h(k integer,discarded integer)", "ALTER TABLE pgi_remote_h DROP COLUMN discarded", "ALTER TABLE pgi_remote ATTACH PARTITION pgi_remote_h FOR VALUES FROM(0) TO(10)", "CREATE INDEX pgi_remote_q ON pgi_remote USING "+method+"(k)", "CREATE INDEX pgi_gap_b ON pgi_gap USING "+method+"(('public.pgi_remote_q'::regclass IS NOT NULL))", "CREATE UNIQUE INDEX pgi_gap_u ON ONLY pgi_gap(k)", "DROP TABLE pgi_gap_h")
							} else {
								queries = append(queries, "CREATE INDEX pgi_gap_b ON pgi_gap USING "+method+"("+key+")"+include)
								if shape == "future_suffix" {
									queries = append(queries, "CREATE INDEX pgi_gap_c ON pgi_gap USING "+method+"(k)")
								}
								queries = append(queries, "CREATE UNIQUE INDEX pgi_gap_u ON ONLY pgi_gap("+key+", ('public.pgi_gap_b'::regclass IS NOT NULL))", "DROP TABLE pgi_gap_h", "CREATE TABLE pgi_remote(k integer)", "CREATE INDEX "+backing+" ON pgi_remote USING "+method+"(('public.pgi_gap_u'::regclass IS NOT NULL))", "CREATE TABLE pgi_gap_h PARTITION OF pgi_gap FOR VALUES FROM(0) TO(10)", "CREATE UNIQUE INDEX pgi_gap_v ON ONLY pgi_gap("+key+", ('public."+backing+"'::regclass IS NOT NULL))", "DROP TABLE pgi_gap_h")
							}
							var enumOID, arrayOID int64
							for _, q := range queries {
								s := fixture.Exec(q, 0)
								s.Prepared = prepared
								fixture.RunStep(t, p.Ctx, db, recorder, s)
								if shape == "displaced_array" && q == "CREATE TYPE public._1_stuntgres_partition_replay AS ENUM ('held')" {
									if err := db.QueryRowContext(p.Ctx, "SELECT oid::bigint,typarray::bigint FROM pg_type WHERE oid='public._1_stuntgres_partition_replay'::regtype").Scan(&enumOID, &arrayOID); err != nil {
										t.Fatal(err)
									}
								}
							}
							if shape == "displaced_array" {
								s := fixture.Select("SELECT e.oid=$1::oid AS retained_enum,a.oid=$2::oid AS retained_array FROM pg_type e JOIN pg_type a ON a.oid=e.typarray WHERE e.oid='public._1_stuntgres_partition_replay'::regtype", []string{"retained_enum", "retained_array"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}, enumOID, arrayOID)
								fixture.RunStep(t, p.Ctx, db, recorder, s)
								fixture.RunStep(t, p.Ctx, db, recorder, fixture.Prepared(s))
							}
							if shape == "remote" {
								s := fixture.Exec("INSERT INTO pgi_remote VALUES(7)", 1)
								s.Prepared = prepared
								fixture.RunStep(t, p.Ctx, db, recorder, s)
							}
						}
						check := func(t *testing.T, db *sql.DB, recorder *fixture.Recorder, owner string) {
							type fact struct {
								name, table, kind, method, key, definition string
								unique, valid                            bool
							}
							bkey := "1"
							if include != "" {
								bkey = "1 2"
							}
							items := []fact{{"pgi_gap_b", "pgi_gap", "I", method, bkey, "CREATE INDEX pgi_gap_b ON ONLY public.pgi_gap USING " + method + " (" + key + ")" + include, false, true}, {"pgi_gap_u", "pgi_gap", "I", "btree", "1 0", "CREATE UNIQUE INDEX pgi_gap_u ON ONLY public.pgi_gap USING btree (" + key + ", (('pgi_gap_b'::regclass IS NOT NULL)))", true, false}}
							var edges, members, data [][]any
							if shape == "displaced_array" {
								items[1].key, items[1].definition = "1", "CREATE UNIQUE INDEX pgi_gap_u ON ONLY public.pgi_gap USING btree (k)"
								items = append(items, fact{"pgi_gap_v", "pgi_gap", "I", "btree", "1 0", "CREATE UNIQUE INDEX pgi_gap_v ON ONLY public.pgi_gap USING btree (k, (('_1_stuntgres_partition_replay'::regtype IS NOT NULL)))", true, false})
							} else if shape == "remote" {
								items[0].key, items[0].definition = "0", "CREATE INDEX pgi_gap_b ON ONLY public.pgi_gap USING "+method+" ((('pgi_remote_q'::regclass IS NOT NULL)))"
								items[1].key, items[1].definition = "1", "CREATE UNIQUE INDEX pgi_gap_u ON ONLY public.pgi_gap USING btree (k)"
								items = append(items, fact{"pgi_remote_q", "pgi_remote", "I", method, "1", "CREATE INDEX pgi_remote_q ON ONLY public.pgi_remote USING " + method + " (k)", false, true}, fact{"pgi_remote_h_k_idx", "pgi_remote_h", "i", method, "1", "CREATE INDEX pgi_remote_h_k_idx ON public.pgi_remote_h USING " + method + " (k)", false, true})
								edges = [][]any{{"pgi_remote_h_k_idx", "pgi_remote_q", int64(1), false}}
								members, data = [][]any{{"pgi_remote_h", "pgi_remote", int64(1), false}}, [][]any{{int64(7)}}
							} else {
								items = append(items, fact{backing, "pgi_remote", "i", method, "0", "CREATE INDEX " + backing + " ON public.pgi_remote USING " + method + " ((('pgi_gap_u'::regclass IS NOT NULL)))", false, true}, fact{"pgi_gap_v", "pgi_gap", "I", "btree", "1 0", "CREATE UNIQUE INDEX pgi_gap_v ON ONLY public.pgi_gap USING btree (" + key + ", (('" + backing + "'::regclass IS NOT NULL)))", true, false})
								if shape == "future_suffix" {
									items = append(items, fact{"pgi_gap_c", "pgi_gap", "I", method, "1", "CREATE INDEX pgi_gap_c ON ONLY public.pgi_gap USING " + method + " (k)", false, true})
								}
							}
							var rows [][]any
							for _, item := range items {
								rows = append(rows, []any{item.name, item.table, item.kind, item.method, item.key, true, true, true, item.unique, item.valid, true, true, item.definition})
							}
							metadata := fixture.Select("SELECT c.relname,t.relname,c.relkind,am.amname,i.indkey::text,i.indexrelid=('public.' || c.relname)::regclass AS index_id,i.indrelid=('public.' || t.relname)::regclass AS table_id,c.relowner=t.relowner AS same_owner,i.indisunique,i.indisvalid,i.indisready,i.indislive,pg_get_indexdef(c.oid) AS definition FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_am am ON am.oid=c.relam WHERE t.relnamespace='public'::regnamespace AND t.relname IN ('pgi_gap','pgi_remote','pgi_remote_h')", []string{"relname", "relname", "relkind", "amname", "indkey", "index_id", "table_id", "same_owner", "indisunique", "indisvalid", "indisready", "indislive", "definition"}, []string{"NAME", "NAME", "CHAR", "NAME", "TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"}, rows)
							var scratch [][]any
							if shape != "remote" && shape != "displaced_array" {
								scratch = [][]any{{backing}}
							}
							transients := fixture.Select("SELECT relname FROM pg_class WHERE relnamespace='public'::regnamespace AND relname LIKE '%stuntgres_partition_repla%'", []string{"relname"}, []string{"NAME"}, scratch)
							transients.Bag = true
							metadata.Bag = true
							links := fixture.Select("SELECT c.relname,p.relname,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relnamespace='public'::regnamespace AND p.relkind='I' AND (p.relname LIKE 'pgi_gap_%' OR p.relname='pgi_remote_q')", []string{"relname", "relname", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "INT4", "BOOL"}, edges)
							links.Bag = true
							tables := fixture.Select("SELECT c.relname,p.relname,h.inhseqno,h.inhdetachpending FROM pg_inherits h JOIN pg_class c ON c.oid=h.inhrelid JOIN pg_class p ON p.oid=h.inhparent WHERE p.relnamespace='public'::regnamespace AND p.relname IN ('pgi_gap','pgi_remote')", []string{"relname", "relname", "inhseqno", "inhdetachpending"}, []string{"NAME", "NAME", "INT4", "BOOL"}, members)
							tables.Bag = true
							steps := []fixture.Step{metadata, links, tables, transients, fixture.Select("SELECT k FROM pgi_remote ORDER BY k", []string{"k"}, []string{"INT4"}, data), fixture.Select("SELECT count(*) AS n FROM pgi_gap", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}), fixture.Select("SELECT count(*) AS n FROM pg_class WHERE relnamespace='public'::regnamespace AND relname='pgi_gap_h'", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}})}
							types := int64(0)
							if shape == "future_type" {
								types = 1
							}
							steps = append(steps, fixture.Select("SELECT count(*) AS n FROM pg_type WHERE typnamespace='public'::regnamespace AND typname='__1_stuntgres_partition_replay'", []string{"n"}, []string{"INT8"}, [][]any{{types}}))
							if shape == "displaced_array" {
								types := fixture.Select(`SELECT e.typname,a.typname,e.typtype,a.typtype,
 e.oid='public._1_stuntgres_partition_replay'::regtype AS enum_id,
 a.oid='public.___1_stuntgres_partition_replay'::regtype AS array_id,
 e.oid>0 AND a.oid>0 AND e.oid<>a.oid AS distinct_ids,
 a.typelem=e.oid AS reciprocal,e.typowner=$1::regrole AS enum_owner,
 a.typowner=e.typowner AS array_owner,a.typnamespace=e.typnamespace AS same_namespace
FROM pg_type e JOIN pg_type a ON a.oid=e.typarray
WHERE e.typnamespace='public'::regnamespace AND e.typname='_1_stuntgres_partition_replay'`,
									[]string{"typname", "typname", "typtype", "typtype", "enum_id", "array_id", "distinct_ids", "reciprocal", "enum_owner", "array_owner", "same_namespace"},
									[]string{"NAME", "NAME", "CHAR", "CHAR", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
									[][]any{{"_1_stuntgres_partition_replay", "___1_stuntgres_partition_replay", "e", "b", true, true, true, true, true, true, true}}, owner)
								steps = append(steps, types,
									fixture.Select("SELECT typname FROM pg_type WHERE typnamespace='public'::regnamespace AND typname LIKE '%stuntgres_partition_replay%' ORDER BY typname", []string{"typname"}, []string{"NAME"}, [][]any{{"_1_stuntgres_partition_replay"}, {"___1_stuntgres_partition_replay"}}),
									fixture.Select("SELECT enum_range(NULL::public._1_stuntgres_partition_replay)::text AS labels", []string{"labels"}, []string{"TEXT"}, [][]any{{"{held}"}}))
							}
							for _, s := range steps {
								fixture.RunStep(t, p.Ctx, db, recorder, s)
								fixture.RunStep(t, p.Ctx, db, recorder, fixture.Prepared(s))
							}
						}
						t.Run("source", func(t *testing.T) {
							seed(t, b.DB, b.Recorder)
							check(t, b.DB, b.Recorder, fixture.PGTableViewsOwner(b))
						})
						t.Run("replay", func(t *testing.T) {
							if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
								t.Fatal(err)
							}
							seed(t, p.Memory, p.MemoryRecord)
							check(t, p.Memory, p.MemoryRecord, "postgres")
							dump := fixture.CheckDump(t, p)
							if b.PG {
								for _, q := range []string{cleanup, string(dump)} {
									if _, err := b.DB.ExecContext(p.Ctx, q); err != nil {
										t.Fatal("actual emitted replay", err)
									}
								}
							} else {
								clone := fixture.NewFixture(t, false, true)
								if err := stuntgres.Restore(p.Ctx, clone.Native, bytes.NewReader(dump)); err != nil {
									t.Fatal(err)
								}
								check(t, clone.Memory, clone.MemoryRecord, "postgres")
								var before bytes.Buffer
								if err := stuntgres.Dump(p.Ctx, clone.Native, &before); err != nil {
									t.Fatal(err)
								}
								for _, name := range []string{"__a_stuntgres_partition_replay", "__a_stuntgres_partition_replay_extra"} {
									refused := append([]byte(nil), dump...)
									refused = append(refused, ("CREATE TABLE public." + name + "(k INT); DROP TABLE public." + name + ";")...)
									fixture.AssertDiagnostic(t, stuntgres.Restore(p.Ctx, clone.Native, bytes.NewReader(refused)), &fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: "restore accepts only generated empty partition replay teardown"})
									check(t, clone.Memory, clone.MemoryRecord, "postgres")
									var after bytes.Buffer
									if err := stuntgres.Dump(p.Ctx, clone.Native, &after); err != nil || !bytes.Equal(before.Bytes(), after.Bytes()) {
										t.Fatal("unpaired queued teardown partially published", name, err)
									}
								}
								if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
									t.Fatal(err)
								}
								fixture.CheckRoundtrip(t, p, dump)
							}
							check(t, b.DB, b.Recorder, "postgres")
						})
					})
				})
			}
		}
	}
}
