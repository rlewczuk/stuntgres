package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
)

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
		unchanged(func() error {
			return stuntgres.Restore(p.Ctx, p.Native, fixture.CatalogControlFailingReader{Err: failure})
		}, failure)
		// Cancellation happens while reading input, before staged SQL execution.
		ctx, cancel := context.WithCancel(p.Ctx)
		defer cancel()
		unchanged(func() error {
			return stuntgres.Restore(ctx, p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel})
		}, context.Canceled)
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
