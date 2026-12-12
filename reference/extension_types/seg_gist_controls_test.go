package reference_test

import (
	"bytes"
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

var segGiSTRenamed = segGiSTCatalogNames{"seg_idx", "seg_saved_gist_ops", "seg_saved_gist_family"}

func segGiSTControlSeed(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	segGiSTSeed(t, p, b, c)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(segGiSTDefault, 0))
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(fixture.Exec(segGiSTCreateExplicit(segGiSTExplicit, segGiSTTable, "s", "seg_idx.gist_seg_ops"), 0)))
}

func segGiSTControlRename(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	before := segGiSTOriginal.indexIDs(t, p, c, segGiSTIndex, segGiSTExplicit)
	run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
	run(fixture.Exec("ALTER OPERATOR CLASS seg_idx.gist_seg_ops USING gist RENAME TO seg_saved_gist_ops", 0))
	run(fixture.Prepared(fixture.Exec("ALTER OPERATOR FAMILY seg_idx.gist_seg_ops USING gist RENAME TO seg_saved_gist_family", 0)))
	if after := segGiSTRenamed.indexIDs(t, p, c, segGiSTIndex, segGiSTExplicit); !reflect.DeepEqual(after, before) {
		t.Fatalf("rename replaced identities: %v want %v", after, before)
	}
	for _, prepared := range []bool{false, true} {
		queryIntError(t, p, b, c, segGiSTBadIndex+"(s seg_idx.gist_seg_ops)", prepared, false, false, segGiSTOldClassDiagnostic())
		run(segGiSTNoIndex("seg_bad_i"))
	}
	run(fixture.Prepared(fixture.Exec(segGiSTCreateExplicit("seg_bad_i", segGiSTTable, "s", "seg_idx.seg_saved_gist_ops"), 0)))
	segGiSTRenamed.indexChecks(run, "seg_bad_i", "seg_oracle", "s", true)
	run(fixture.Exec("DROP INDEX public.seg_bad_i", 0))
}

func segGiSTControlPairCatalog(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, names segGiSTCatalogNames) {
	t.Helper()
	both := func(s fixture.Step) { segIntervalBoth(t, p, b, c, s) }
	names.indexChecks(both, segGiSTIndex, "seg_oracle", "s", false)
	names.indexChecks(both, segGiSTExplicit, "seg_oracle", "s", true)
}

func segGiSTControlCheck(t *testing.T, p *fixture.Pair, b fixture.Backend, c fixture.Executor, written bool) {
	t.Helper()
	both := func(s fixture.Step) { segIntervalBoth(t, p, b, c, s) }
	segGiSTRenamed.familyChecks(both)
	segGiSTControlPairCatalog(t, p, b, c, segGiSTRenamed)
	rows, same, overlap := segGiSTSeedRows, []int64{2, 8}, []int64{1, 2, 3, 4, 5, 8}
	if written {
		rows, same, overlap = segGiSTWrittenRows, []int64{8}, segGiSTWrittenOverlap
	}
	both(segGiSTDataStep(b, segGiSTData, "s", rows))
	both(segGiSTFilter(b, "&&", segGiSTProbe, overlap...))
	both(segGiSTFilter(b, "=", segGiSTProbe, same...))
	both(segGiSTIDs(b, "SELECT id FROM "+segGiSTTable+" WHERE s IS NULL ORDER BY id", []int64{7}))
}

func segGiSTTextBridge(b fixture.Backend, rhs any, ids ...int64) fixture.Step {
	step := segGiSTFilter(b, "&&", rhs, ids...)
	step.Query = strings.Replace(step.Query, "$1::", "$1::text::", 1)
	return step
}

func segGiSTHeldBridge(t *testing.T, p *fixture.Pair, b fixture.Backend, held fixture.HeldStatement, ids ...int64) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, held, b.Recorder, segGiSTTextBridge(b, segGiSTProbe, ids...))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, segGiSTTextBridge(b, nil))
}

func segGiSTPending(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) (*sql.Rows, []any) {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, segGiSTData)
	if err != nil {
		t.Fatal(err)
	}
	cols, err := rows.ColumnTypes()
	if err != nil {
		rows.Close()
		t.Fatal(err)
	}
	segMetadata(t, b.PG, cols, []string{"id", "s"}, []bool{false, true})
	segGiSTIDMetadata(t, b, cols[0])
	return rows, segIntervalMetadataSnapshot(cols)
}

func segGiSTConsumePending(t *testing.T, rows *sql.Rows, metadata []any, want [][]any) {
	t.Helper()
	cols, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(segIntervalMetadataSnapshot(cols), metadata) {
		t.Fatal("native replacement changed metadata reported by the retained cursor")
	}
	segIntervalRetained(t, rows, want)
}

func segGiSTDump(t *testing.T, p *fixture.Pair) string {
	t.Helper()
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal("seg GiST Dump:", err)
	}
	return dump.String()
}

func segGiSTRestore(t *testing.T, p *fixture.Pair, emitted string) {
	t.Helper()
	if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
		t.Fatal("seg GiST Restore:", err)
	}
}

func segGiSTResetRestore(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, emitted string) {
	t.Helper()
	if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
		t.Fatal("seg GiST Reset:", err)
	}
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select("SELECT extname FROM pg_extension WHERE extname='seg'", []string{"extname"}, []string{"NAME"}, nil))
	fixture.RunStep(t, p.Ctx, c, b.Recorder, segGiSTNoIndex(segGiSTIndex))
	segGiSTRestore(t, p, emitted)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(segGiSTPath, 0))
}

func segGiSTAssertDump(t *testing.T, emitted string) {
	t.Helper()
	extension := strings.Index(emitted, `CREATE EXTENSION "seg"`)
	table := strings.Index(emitted, `CREATE TABLE "public"."seg_oracle"`)
	index := strings.Index(emitted, `CREATE INDEX "seg_oracle_i"`)
	explicit := strings.Index(emitted, `CREATE INDEX "seg_oracle_explicit_i"`)
	if extension < 0 || table <= extension || index <= table || explicit <= table || strings.Count(emitted, `CREATE EXTENSION "seg"`) != 1 {
		t.Fatal("Dump did not order the one installed seg provider before its table and both index consumers")
	}
	const explicitKey = `CREATE INDEX "seg_oracle_explicit_i" ON "public"."seg_oracle" USING gist ("s" "seg_idx"."seg_saved_gist_ops");`
	if !strings.Contains(emitted, explicitKey) {
		t.Fatalf("explicit index did not use the current qualified class: %s", strings.SplitN(emitted[explicit:], "\n", 2)[0])
	}
	var renamedClass, renamedFamily bool
	for line := range strings.SplitSeq(emitted[extension:min(index, explicit)], "\n") {
		renamedClass = renamedClass || strings.HasPrefix(line, "ALTER OPERATOR CLASS ") && strings.HasSuffix(line, ` RENAME TO "seg_saved_gist_ops";`)
		renamedFamily = renamedFamily || strings.HasPrefix(line, "ALTER OPERATOR FAMILY ") && strings.HasSuffix(line, ` RENAME TO "seg_saved_gist_family";`)
	}
	if !renamedClass || !renamedFamily {
		t.Fatal("Dump did not replay class/family renames before dependent indexes")
	}
	for line := range strings.SplitSeq(emitted, "\n") {
		if strings.HasPrefix(line, "CREATE TYPE ") || strings.HasPrefix(line, "CREATE FUNCTION ") || strings.HasPrefix(line, "CREATE OPERATOR ") ||
			strings.HasPrefix(line, "ALTER OPERATOR FAMILY ") && strings.Contains(line, " ADD ") {
			t.Fatalf("Dump duplicated an extension-owned declaration: %s", line)
		}
	}
}

func segGiSTNativeControl(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, emitted string) {
	t.Helper()
	segGiSTAssertDump(t, emitted)
	overlap := []int64{1, 2, 3, 4, 5, 8}
	bridge := segGiSTHold(t, p, c, segGiSTTextBridge(b, segGiSTProbe, overlap...).Query)
	defer bridge.Statement.Close()
	segGiSTHeldBridge(t, p, b, bridge, overlap...)
	nominal := segGiSTFilter(b, "&&", segGiSTProbe, overlap...)
	stale := segGiSTHold(t, p, c, nominal.Query)
	defer stale.Statement.Close()
	fixture.RunStep(t, p.Ctx, stale, b.Recorder, nominal)
	rows, metadata := segGiSTPending(t, p, b, c)
	defer rows.Close()
	segGiSTResetRestore(t, p, b, c, emitted)
	segGiSTControlCheck(t, p, b, c, false)
	segGiSTHeldBridge(t, p, b, bridge, overlap...)
	bad := fixture.ErrorDiagnostic(nominal.Query, fixture.ControlsReferenceDiagnostic("0A000", "cached plan must not change parameter type"), segGiSTProbe)
	bad.SelectRows, bad.ErrorStage = true, "execute"
	fixture.RunStep(t, p.Ctx, stale, b.Recorder, bad)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(nominal))
	segGiSTConsumePending(t, rows, metadata, segGiSTSeedRows)
	sourceIDs := segGiSTRenamed.indexIDs(t, p, c, segGiSTIndex, segGiSTExplicit)
	sourceDump := segGiSTDump(t, p)
	if sourceDump != emitted {
		t.Fatal("same-driver replay changed canonical Dump bytes")
	}

	// Isolated replay mints its own catalog. Learn the actual candidate IDs
	// from a fresh uncollided import, not the original live allocator.
	baseline := fixture.NewFixture(t, false, true)
	segGiSTRestore(t, baseline, emitted)
	bc, err := baseline.Memory.Conn(baseline.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer bc.Close()
	uncollided := segGiSTRenamed.indexIDs(t, baseline, bc, segGiSTIndex, segGiSTExplicit)

	target := fixture.NewFixture(t, false, true)
	db := target.Backends()[0]
	dc, err := db.DB.Conn(target.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dc.Close()
	segIntervalRetainCollisions(t, target, dc, [3]int64{uncollided["type"], uncollided["class"], uncollided["family"]})
	// This helper reads genuine retained pg_class/pg_type/pg_namespace rows;
	// it is independent of the names created by the collision setup.
	temp := fixture.CubeComparisonTemporaryIDs(t, target, dc)
	segGiSTRestore(t, target, emitted)
	fixture.RunStep(t, target.Ctx, dc, db.Recorder, fixture.Exec(segGiSTPath, 0))
	mapped := segGiSTRenamed.indexIDs(t, target, dc, segGiSTIndex, segGiSTExplicit)
	for _, role := range []string{"type", "class", "family"} {
		if mapped[role] == uncollided[role] {
			t.Fatalf("destination %s retained colliding id %d", role, mapped[role])
		}
	}
	checkTemp := func() {
		if got := fixture.CubeComparisonTemporaryIDs(t, target, dc); !reflect.DeepEqual(got, temp) {
			t.Fatalf("retained TEMP identities changed: %v want %v", got, temp)
		}
		fixture.RunStep(t, target.Ctx, dc, db.Recorder, fixture.Select("SELECT v FROM pg_temp.seg_interval_allocator_0", []string{"v"}, []string{"INT4"}, [][]any{{int64(42)}}))
	}
	checkTemp()
	segGiSTControlCheck(t, target, db, dc, false)
	if segGiSTDump(t, target) != emitted {
		t.Fatal("independent remint changed deterministic Dump bytes")
	}
	destinationHeld := segGiSTHold(t, target, dc, segGiSTTextBridge(db, segGiSTProbe).Query)
	defer destinationHeld.Statement.Close()
	segGiSTHeldBridge(t, target, db, destinationHeld, overlap...)
	segGiSTWriteCorpus(t, target, db, dc)
	segGiSTControlCheck(t, target, db, dc, true)
	segGiSTHeldBridge(t, target, db, destinationHeld, segGiSTWrittenOverlap...)
	segGiSTHeldBridge(t, p, b, bridge, overlap...)
	if got := segGiSTRenamed.indexIDs(t, p, c, segGiSTIndex, segGiSTExplicit); !reflect.DeepEqual(got, sourceIDs) || segGiSTDump(t, p) != sourceDump {
		t.Fatal("destination writes changed source identities or Dump bytes")
	}

	old, oldMetadata := segGiSTPending(t, target, db, dc)
	defer old.Close()
	before := segGiSTDump(t, target)
	want := fixture.ControlsReferenceDiagnostic("22023", `value 9 out of bounds for option "fillfactor"`)
	want.Detail = `Valid values are between "10" and "100".`
	const late = "\nCREATE INDEX seg_late_bad_i ON public.seg_oracle USING gist(s seg_idx.seg_saved_gist_ops) WITH (fillfactor=9);\n"
	fixture.AssertDiagnostic(t, stuntgres.Restore(target.Ctx, target.Native, strings.NewReader(emitted+late)), &want)
	if segGiSTDump(t, target) != before || !reflect.DeepEqual(segGiSTRenamed.indexIDs(t, target, dc, segGiSTIndex, segGiSTExplicit), mapped) {
		t.Fatal("late failed Restore changed destination identities or Dump bytes")
	}
	fixture.RunStep(t, target.Ctx, dc, db.Recorder, segGiSTNoIndex("seg_late_bad_i"))
	segGiSTControlCheck(t, target, db, dc, true)
	segGiSTHeldBridge(t, target, db, destinationHeld, segGiSTWrittenOverlap...)
	checkTemp()
	segGiSTConsumePending(t, old, oldMetadata, segGiSTWrittenRows)
}

func segGiSTStockTeardown(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP TABLE "+segGiSTTable, 0))
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP SCHEMA seg_idx CASCADE", 0))
}

func TestReferenceSegGiSTControls(t *testing.T) {
	var emitted string
	segGiSTScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		segGiSTControlSeed(t, p, b, c)
		segGiSTControlRename(t, p, b, c)
		segGiSTControlCheck(t, p, b, c, false)
		if !b.PG {
			emitted = segGiSTDump(t, p)
			segGiSTNativeControl(t, p, b, c, emitted)
			return
		}
		// Exercise stock SQL replacement even when the native feature has not
		// been implemented yet. The actual native-emitted replay is separate.
		held := segGiSTHold(t, p, c, segGiSTTextBridge(b, segGiSTProbe).Query)
		defer held.Statement.Close()
		segGiSTHeldBridge(t, p, b, held, 1, 2, 3, 4, 5, 8)
		segGiSTStockTeardown(t, p, b, c)
		segGiSTControlSeed(t, p, b, c)
		segGiSTControlRename(t, p, b, c)
		segGiSTControlCheck(t, p, b, c, false)
		segGiSTHeldBridge(t, p, b, held, 1, 2, 3, 4, 5, 8)
		segGiSTWriteCorpus(t, p, b, c)
		segGiSTControlCheck(t, p, b, c, true)
		segGiSTHeldBridge(t, p, b, held, segGiSTWrittenOverlap...)
		segGiSTStockTeardown(t, p, b, c)
	})
	if *fixture.Mode {
		t.Run("emitted-replay", func(t *testing.T) {
			fixture.SchemaReferenceCleanup(t, "seg_idx", "__stuntgres_install_1", "__stuntgres_array_identity")
			p := fixture.NewScenario(t)
			backends := p.Backends()
			if emitted == "" {
				b := backends[0]
				c, err := b.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				segGiSTControlSeed(t, p, b, c)
				segGiSTControlRename(t, p, b, c)
				emitted = segGiSTDump(t, p)
			}
			b := backends[1]
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
				t.Fatalf("PostgreSQL rejected actual emitted seg GiST SQL: %#v", fixture.ExtractDiagnostic(t, err))
			}
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(segGiSTPath, 0))
			segGiSTControlCheck(t, p, b, c, false)
			held := segGiSTHold(t, p, c, segGiSTTextBridge(b, segGiSTProbe).Query)
			defer held.Statement.Close()
			segGiSTHeldBridge(t, p, b, held, 1, 2, 3, 4, 5, 8)
		})
	}
}

func TestReferenceSegGiSTFeatureSmoke(t *testing.T) {
	segGiSTScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		segGiSTSeed(t, p, b, c)
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		run(segGiSTFilter(b, "&&", segGiSTProbe, 1, 2, 3, 4, 5, 8))
		if b.PG {
			segGiSTPhysical(t, p, b, c, false, segGiSTProbe, segGiSTStrategies[2:3])
		}
		held := segGiSTHold(t, p, c, segGiSTTextBridge(b, segGiSTProbe).Query)
		defer held.Statement.Close()
		run(fixture.Exec(segGiSTDefault, 0))
		if b.PG {
			segGiSTPhysical(t, p, b, c, true, segGiSTProbe, segGiSTStrategies[2:3])
		}
		run(fixture.Exec(segGiSTCreateExplicit(segGiSTExplicit, segGiSTTable, "s", "seg_idx.gist_seg_ops"), 0))
		segGiSTControlPairCatalog(t, p, b, c, segGiSTOriginal)
		run(segGiSTFilter(b, "=", segGiSTProbe, 2, 8))
		run(segGiSTIDs(b, "SELECT id FROM "+segGiSTTable+" WHERE s IS NULL ORDER BY id", []int64{7}))
		segGiSTWriteCorpus(t, p, b, c)
		segGiSTHeldBridge(t, p, b, held, segGiSTWrittenOverlap...)
		if b.PG {
			segGiSTStockTeardown(t, p, b, c)
			segGiSTControlSeed(t, p, b, c)
			segGiSTWriteCorpus(t, p, b, c)
		} else {
			segGiSTResetRestore(t, p, b, c, segGiSTDump(t, p))
		}
		segGiSTControlPairCatalog(t, p, b, c, segGiSTOriginal)
		segGiSTHeldBridge(t, p, b, held, segGiSTWrittenOverlap...)
		run(segGiSTDataStep(b, segGiSTData, "s", segGiSTWrittenRows))
		run(fixture.Prepared(fixture.Exec("INSERT INTO "+segGiSTTable+" VALUES (13,'1')", 1)))
		segGiSTHeldBridge(t, p, b, held, 1, 3, 4, 5, 6, 8, 10, 13)
	})
}
