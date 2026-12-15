package reference_test

import (
	"bytes"
	"fmt"
	"stuntgres"
	fx "stuntgres/reference/fixture"
	"testing"
)

type diag = fx.Diagnostic

func hashBound(parent, child string, modulus, remainder int) string {
	return fmt.Sprintf("ALTER TABLE %s ATTACH PARTITION %s FOR VALUES WITH (MODULUS %d, REMAINDER %d)", parent, child, modulus, remainder)
}

func hashAttach(parent, child string) string { return hashBound(parent, child, 4, 0) }

func hashRow(query string, rows [][]any) fx.Step {
	return fx.Select(query, []string{"k", "s"}, []string{"INT4", "TEXT"}, rows)
}

func hashOrdered(table string, rows [][]any) fx.Step {
	return hashRow("SELECT k,s FROM "+table+" ORDER BY k NULLS FIRST", rows)
}

func hashIsPart(name string, want bool) fx.Step {
	return fx.Select("SELECT relispartition FROM pg_class WHERE relname='"+name+"'", []string{"relispartition"}, []string{"BOOL"}, [][]any{{want}})
}

func hashMember(child, parent string) fx.Step {
	return fx.Select("SELECT inhparent='"+parent+"'::regclass AS parent FROM pg_inherits WHERE inhrelid='"+child+"'::regclass", []string{"parent"}, []string{"BOOL"}, [][]any{{true}})
}

func hashCount(query string, n int64) fx.Step {
	return fx.Select(query, []string{"count"}, []string{"INT8"}, [][]any{{n}})
}

func hashIdx(child string, n int64) fx.Step {
	return hashCount("SELECT count(*) FROM pg_index WHERE indrelid='"+child+"'::regclass", n)
}

func hashAbsent(run func(fx.Step), child, parent string) {
	run(hashCount("SELECT count(*) FROM pg_inherits WHERE inhrelid='"+child+"'::regclass::OID AND inhparent='"+parent+"'::regclass::OID", 0))
	run(hashIsPart(child, false))
}

func TestReferenceHashPartitionAttachRepro(t *testing.T) {
	referenceHashScenario(t, func(t *testing.T, p *fx.Pair, b fx.Backend, prepared bool) {
		run := referenceHashRun(t, p, b, prepared)
		run(fx.Exec("CREATE TABLE p (k INT) PARTITION BY HASH(k)", 0))
		run(fx.Exec("CREATE TABLE c (LIKE p INCLUDING INDEXES)", 0))
		run(fx.Exec(hashAttach("p", "c"), 0))
		run(hashMember("c", "p"))
		run(hashIsPart("c", true))
		for r := 1; r < 4; r++ {
			run(fx.Exec(fmt.Sprintf("CREATE TABLE c%d PARTITION OF p FOR VALUES WITH(MODULUS 4, REMAINDER %d)", r, r), 0))
		}
		run(fx.Select("SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent='p'::regclass ORDER BY c.relname", []string{"relname"}, []string{"NAME"}, [][]any{{"c"}, {"c1"}, {"c2"}, {"c3"}}))
		run(fx.Exec("INSERT INTO p VALUES(0),(1),(2),(3),(NULL)", 5))
		run(fx.Select("SELECT k FROM c ORDER BY k NULLS FIRST", []string{"k"}, []string{"INT4"}, [][]any{{nil}, {int64(0)}, {int64(1)}}))
		run(fx.RangePartitionRows("SELECT k FROM c1", 3))
		run(fx.RangePartitionRows("SELECT k FROM c2", 2))
		run(fx.RangePartitionRows("SELECT k FROM c3"))
		run(hashCount("SELECT count(*) FROM p", 5))
		run(fx.RangePartitionRows("SELECT k FROM ONLY p"))
		run(referenceRangeLeafMiss("INSERT INTO c VALUES(2)", "c", "2"))
	})
}

func TestReferenceHashPartitionAttachCandidateRows(t *testing.T) {
	referenceHashScenario(t, func(t *testing.T, p *fx.Pair, b fx.Backend, prepared bool) {
		run := referenceHashRun(t, p, b, prepared)
		run(fx.Exec("CREATE TABLE p (k INT,s TEXT) PARTITION BY HASH(k)", 0))
		run(fx.Exec("CREATE TABLE c (LIKE p INCLUDING INDEXES)", 0))
		run(fx.Exec("INSERT INTO c VALUES(1,'good'),(2,'bad')", 2))
		attach := hashAttach("p", "c")
		run(fx.ImplicitError(attach, diag{Code: "23514", Message: `partition constraint of relation "c" is violated by some row`, Schema: "public", Table: "c"}))
		hashAbsent(run, "c", "p")
		run(hashRow("SELECT k,s FROM p", nil))
		run(fx.Exec("DELETE FROM c WHERE k=2", 1))
		run(fx.Exec("INSERT INTO c VALUES(NULL,'null')", 1))
		run(fx.Exec(attach, 0))
		run(hashIsPart("c", true))
		want := [][]any{{nil, "null"}, {int64(1), "good"}}
		run(hashOrdered("p", want))
		run(hashOrdered("c", want))
	})
}

func TestReferenceHashPartitionAttachDiagnostics(t *testing.T) {
	referenceHashScenario(t, func(t *testing.T, p *fx.Pair, b fx.Backend, prepared bool) {
		run := referenceHashRun(t, p, b, prepared)
		const factorMsg = "every hash partition modulus must be a factor of the next larger modulus"
		for _, tc := range []struct {
			p, e, q, code, msg, tok string
			d                       diag
		}{
			{"d", "", "ALTER TABLE d ATTACH PARTITION dc DEFAULT", "42P16", "a hash-partitioned table may not have a default partition", "", diag{}},
			{"f", "", "ALTER TABLE f ATTACH PARTITION fc FOR VALUES FROM(0) TO(4)", "42P16", "invalid bound specification for a hash partition", "FROM", diag{}},
			{"o", "CREATE TABLE o1 PARTITION OF o FOR VALUES WITH(MODULUS 4, REMAINDER 2)", hashBound("o", "oc", 2, 0), "42P17", `partition "oc" would overlap partition "o1"`, "WITH", diag{}},
			{"k", "CREATE TABLE k0 PARTITION OF k FOR VALUES WITH(MODULUS 4, REMAINDER 0)", hashBound("k", "kc", 6, 0), "42P17", factorMsg, "", diag{Detail: `The new modulus 6 is not divisible by 4, the modulus of existing partition "k0".`}},
			{"v", "CREATE TABLE v0 PARTITION OF v FOR VALUES WITH(MODULUS 6, REMAINDER 0)", hashBound("v", "vc", 4, 0), "42P17", factorMsg, "", diag{Detail: `The new modulus 4 is not a factor of 6, the modulus of existing partition "v0".`}},
		} {
			c := tc.p + "c"
			run(fx.Exec("CREATE TABLE "+tc.p+"(k INT) PARTITION BY HASH(k)", 0))
			if tc.e != "" {
				run(fx.Exec(tc.e, 0))
			}
			run(fx.Exec("CREATE TABLE "+c+"(k INT)", 0))
			d := tc.d
			if tc.tok != "" {
				d.Position = fx.RangePartitionPosition(tc.q, tc.tok)
			}
			run(fx.RangePartitionError(tc.q, tc.code, tc.msg, d))
			hashAbsent(run, c, tc.p)
		}
		for _, tc := range []struct {
			modulus, remainder int
			code, message      string
		}{
			{0, 0, "42P16", "modulus for hash partition must be an integer value greater than zero"},
			{4, 4, "42P16", "remainder for hash partition must be less than modulus"},
		} {
			run(fx.RangePartitionError(hashBound("d", "dc", tc.modulus, tc.remainder), tc.code, tc.message, diag{}))
		}
		run(fx.Exec(hashBound("k", "kc", 8, 1), 0))
		run(hashIsPart("kc", true))
	})
}

func TestReferenceHashPartitionAttachIndexes(t *testing.T) {
	referenceHashScenario(t, func(t *testing.T, p *fx.Pair, b fx.Backend, prepared bool) {
		run := referenceHashRun(t, p, b, prepared)
		run(fx.Exec("CREATE TABLE r(k INT,s TEXT,x INT,CONSTRAINT ru UNIQUE(k,s),CONSTRAINT rc CHECK(k > 0)) PARTITION BY HASH(k)", 0))
		run(fx.Exec("CREATE INDEX ri ON r(x)", 0))
		run(fx.Exec("CREATE TABLE c(k INT,s TEXT,x INT,CONSTRAINT cu UNIQUE(k,s),CONSTRAINT rc CHECK(k > 0))", 0))
		run(fx.Exec("CREATE INDEX ci ON c(x)", 0))
		run(fx.Exec("INSERT INTO c VALUES(1,'one',10)", 1))
		run(fx.Exec(hashAttach("r", "c"), 0))
		run(fx.PartitionConstraintEdge("cu", "ru", "c"))
		run(fx.PartitionConstraintEdge("ci", "ri", "c"))
		run(fx.Select("SELECT c.relname,i.indisunique,i.indisvalid,i.indisready,i.indislive FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indrelid IN ('r'::regclass,'c'::regclass) ORDER BY c.relname", []string{"relname", "indisunique", "indisvalid", "indisready", "indislive"}, []string{"NAME", "BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{"ci", false, true, true, true}, {"cu", true, true, true, true}, {"ri", false, true, true, true}, {"ru", true, true, true, true}}))
		run(fx.Select("SELECT conname,contype,conislocal,coninhcount FROM pg_constraint WHERE conrelid='c'::regclass ORDER BY conname", []string{"conname", "contype", "conislocal", "coninhcount"}, []string{"NAME", "CHAR", "BOOL", "INT2"}, [][]any{{"cu", "u", false, int64(1)}, {"rc", "c", false, int64(1)}}))
		run(fx.Exec("INSERT INTO r VALUES(17,'seventeen',6)", 1))
		want := [][]any{{int64(1), "one", int64(10)}, {int64(17), "seventeen", int64(6)}}
		run(fx.Select("SELECT k,s,x FROM r ORDER BY k", []string{"k", "s", "x"}, []string{"INT4", "TEXT", "INT4"}, want))
		run(fx.Select("SELECT k,s,x FROM c ORDER BY k", []string{"k", "s", "x"}, []string{"INT4", "TEXT", "INT4"}, want))
		run(fx.PartitionConstraintDuplicate("INSERT INTO r VALUES(1,'one',20)", "c", "cu", "Key (k, s)=(1, one) already exists."))
		run(fx.ImplicitError("INSERT INTO r VALUES(0,'zero',5)", diag{Code: "23514", Message: `new row for relation "c" violates check constraint "rc"`, Detail: "Failing row contains (0, zero, 5).", Schema: "public", Table: "c", Constraint: "rc"}))
		run(hashCount("SELECT count(*) FROM r", 2))
	})
}

func TestReferenceHashPartitionAttachConstraintRejections(t *testing.T) {
	referenceHashScenario(t, func(t *testing.T, p *fx.Pair, b fx.Backend, prepared bool) {
		run := referenceHashRun(t, p, b, prepared)
		run(fx.Exec("CREATE TABLE p(k INT,CONSTRAINT pck CHECK(k > 0)) PARTITION BY HASH(k)", 0))
		run(fx.Exec("CREATE TABLE c(k INT)", 0))
		run(fx.RangePartitionError(hashAttach("p", "c"), "42804", `child table is missing constraint "pck"`, diag{}))
		hashAbsent(run, "c", "p")
		run(fx.Exec("CREATE TABLE p2(k INT,CONSTRAINT pck2 CHECK(k > 0)) PARTITION BY HASH(k)", 0))
		run(fx.Exec("CREATE TABLE c2(k INT,CONSTRAINT pck2 CHECK(k > 1))", 0))
		run(fx.RangePartitionError(hashAttach("p2", "c2"), "42804", `child table "c2" has different definition for check constraint "pck2"`, diag{}))
		hashAbsent(run, "c2", "p2")
	})
}

func TestReferenceHashPartitionAttachTransactions(t *testing.T) {
	referenceHashScenario(t, func(t *testing.T, p *fx.Pair, b fx.Backend, prepared bool) {
		run := referenceHashRun(t, p, b, prepared)
		for i, sp := range []bool{false, true} {
			tag := fmt.Sprintf("t%d", i)
			pa, ch, sib := tag+"p", tag+"c", tag+"s"
			run(fx.Exec("CREATE TABLE "+pa+"(k INT,s TEXT,CONSTRAINT "+tag+"k UNIQUE(k)) PARTITION BY HASH(k)", 0))
			run(fx.Exec("CREATE TABLE "+sib+" PARTITION OF "+pa+" FOR VALUES WITH(MODULUS 4, REMAINDER 2)", 0))
			run(fx.Exec("CREATE TABLE "+ch+"(k INT,s TEXT)", 0))
			run(fx.Exec("INSERT INTO "+ch+" VALUES(1,'one'),(NULL,'null')", 2))
			tx, err := b.DB.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			do := func(s fx.Step) { s.Prepared = prepared; fx.RunStep(t, p.Ctx, tx, b.Recorder, s) }
			if sp {
				do(fx.Exec("SAVEPOINT before_attach", 0))
			}
			do(fx.Exec(hashAttach(pa, ch), 0))
			do(hashMember(ch, pa))
			do(hashIdx(ch, 1))
			w := [][]any{{nil, "null"}, {int64(1), "one"}}
			do(hashOrdered(pa, w))
			if sp {
				do(fx.Exec("ROLLBACK TO SAVEPOINT before_attach", 0))
			} else if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			run(hashRow("SELECT k,s FROM "+pa, nil))
			hashAbsent(run, ch, pa)
			run(hashIdx(ch, 0))
			run(hashOrdered(ch, w))
			if sp {
				do(fx.Exec("RELEASE SAVEPOINT before_attach", 0))
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			}
			run(fx.Exec(hashAttach(pa, ch), 0))
			run(hashIdx(ch, 1))
			run(hashOrdered(pa, w))
		}
	})
}

func TestReferenceHashPartitionAttachRestore(t *testing.T) {
	referenceHashScenario(t, func(t *testing.T, p *fx.Pair, b fx.Backend, prepared bool) {
		run := referenceHashRun(t, p, b, prepared)
		run(fx.Exec("CREATE TABLE rp(k INT,s TEXT,CONSTRAINT rk UNIQUE(k,s)) PARTITION BY HASH(k)", 0))
		run(fx.Exec("CREATE TABLE rc(k INT,s TEXT,CONSTRAINT rex UNIQUE(k,s))", 0))
		run(fx.Exec(hashAttach("rp", "rc"), 0))
		run(fx.Exec("INSERT INTO rp VALUES(1,'one'),(NULL,'null')", 2))
		check := func(db fx.Executor, rec *fx.Recorder) {
			do := func(s fx.Step) { s.Prepared = prepared; fx.RunStep(t, p.Ctx, db, rec, s) }
			do(hashMember("rc", "rp"))
			do(hashIsPart("rc", true))
			w := [][]any{{nil, "null"}, {int64(1), "one"}}
			do(hashOrdered("rp", w))
			do(hashOrdered("rc", w))
			do(fx.PartitionConstraintEdge("rex", "rk", "rc"))
		}
		check(b.DB, b.Recorder)
		if b.PG {
			return
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		var dump bytes.Buffer
		must(stuntgres.Dump(p.Ctx, p.Native, &dump))
		must(stuntgres.Reset(p.Ctx, p.Native))
		must(stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())))
		check(b.DB, b.Recorder)
		var redump bytes.Buffer
		must(stuntgres.Dump(p.Ctx, p.Native, &redump))
		if !bytes.Equal(dump.Bytes(), redump.Bytes()) {
			t.Fatal("attached hash partition roundtrip changed")
		}
		run(fx.Exec("INSERT INTO rp VALUES(17,'seventeen')", 1))
		w := [][]any{{nil, "null"}, {int64(1), "one"}, {int64(17), "seventeen"}}
		run(hashOrdered("rp", w))
		run(hashOrdered("rc", w))
	})
}
