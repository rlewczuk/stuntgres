package reference_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceValueSizeNodeTree(t *testing.T) {
	p := fixture.NewScenario(t)

	// Setup public pg_node_tree carriers:
	// - pg_type.typdefaultbin (information_schema.time_stamp: 58-byte SQLVALUEFUNCTION)
	// - pg_attrdef.adbin (DEFAULT 1: 148-byte Const -> 152)
	// - pg_constraint.conbin (CHECK (v > 0))
	// - pg_index.indexprs / indpred
	// - pg_class.relpartbound (hash partition: 140-byte PartitionBoundSpec -> 144)
	// - pg_policy.polqual, pg_trigger.tgqual, pg_proc.prosqlbody, pg_rewrite.ev_action
	// - NULL pg_node_tree carrier (typdefaultbin IS NULL)
	for _, stmt := range []string{
		"CREATE TABLE vs_nt_src(v integer DEFAULT 1 CONSTRAINT vs_nt_chk CHECK (v > 0))",
		"CREATE INDEX vs_nt_idx ON vs_nt_src((v + 1)) WHERE v > 1",
		"CREATE POLICY vs_nt_pol ON vs_nt_src USING (v > 1)",
		"CREATE FUNCTION vs_nt_trg_fn() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
		"CREATE TRIGGER vs_nt_trg BEFORE INSERT ON vs_nt_src FOR EACH ROW WHEN (NEW.v > 1) EXECUTE FUNCTION vs_nt_trg_fn()",
		"CREATE FUNCTION vs_nt_atomic() RETURNS integer BEGIN ATOMIC SELECT 1; END",
		"CREATE TABLE vs_nt_part(v integer) PARTITION BY HASH(v)",
		"CREATE TABLE vs_nt_hash PARTITION OF vs_nt_part FOR VALUES WITH (MODULUS 4, REMAINDER 1)",
		"CREATE VIEW vs_nt_view AS SELECT v FROM vs_nt_src",
		"CREATE TABLE vs_nt_saved(id integer, tree pg_node_tree)",
		"INSERT INTO vs_nt_saved SELECT 1, typdefaultbin FROM pg_type WHERE typnamespace='information_schema'::regnamespace AND typname='time_stamp'",
		"INSERT INTO vs_nt_saved SELECT 2, adbin FROM pg_attrdef WHERE adrelid='vs_nt_src'::regclass",
		"INSERT INTO vs_nt_saved SELECT 3, relpartbound FROM pg_class WHERE oid='vs_nt_hash'::regclass",
		"INSERT INTO vs_nt_saved VALUES (4, NULL)",
	} {
		affected := int64(0)
		if len(stmt) >= 6 && stmt[:6] == "INSERT" {
			affected = 1
		}
		p.Step(t, fixture.Exec(stmt, affected))
	}

	// Stored pg_node_tree cells in a user table (default EXTENDED storage):
	// id=1: 58-byte SQLVALUEFUNCTION -> short-packed 59 on BOTH PG 18.6 and native.
	// id=2: 147-byte Const 1 -> 4-byte header 151 on BOTH PG 18.6 and native.
	// id=3: 134-byte PartitionBoundSpec -> 4-byte header 138 on BOTH PG 18.6 and native.
	// id=4: NULL -> typed NULLs (INT4/TEXT/OID).
	savedStep := fixture.Select(
		"SELECT id, pg_column_size(tree) AS sz, pg_column_compression(tree) AS comp, pg_column_toast_chunk_id(tree) AS chunk FROM vs_nt_saved ORDER BY id",
		[]string{"id", "sz", "comp", "chunk"},
		[]string{"INT4", "INT4", "TEXT", "OID"},
		[][]any{
			{int64(1), int64(59), nil, nil},
			{int64(2), int64(151), nil, nil},
			{int64(3), int64(138), nil, nil},
			{int64(4), nil, nil, nil},
		},
	)
	p.Step(t, savedStep)
	p.Step(t, fixture.Prepared(savedStep))

	// Direct catalog carriers (> 126 bytes -> 4-byte header on both backends):
	// adbin (147+4=151), relpartbound (134+4=138), and NULL typdefaultbin on int4.
	for _, tc := range []struct {
		query string
		size  any
	}{
		{"SELECT pg_column_size(adbin) AS n, pg_column_compression(adbin) AS c, pg_column_toast_chunk_id(adbin) AS k FROM pg_attrdef WHERE adrelid='vs_nt_src'::regclass", int64(151)},
		{"SELECT pg_column_size(relpartbound) AS n, pg_column_compression(relpartbound) AS c, pg_column_toast_chunk_id(relpartbound) AS k FROM pg_class WHERE oid='vs_nt_hash'::regclass", int64(138)},
		{"SELECT pg_column_size(typdefaultbin) AS n, pg_column_compression(typdefaultbin) AS c, pg_column_toast_chunk_id(typdefaultbin) AS k FROM pg_type WHERE oid=23", nil},
	} {
		s := fixture.Select(tc.query, []string{"n", "c", "k"}, []string{"INT4", "TEXT", "OID"}, [][]any{{tc.size, nil, nil}})
		p.Step(t, s)
		p.Step(t, fixture.Prepared(s))
	}

	// Independent exact payload-length witnesses across remaining catalog carriers
	// (pg_type.typdefaultbin, pg_constraint.conbin, pg_index.indexprs/indpred,
	// pg_policy.polqual, pg_trigger.tgqual, pg_proc.prosqlbody, pg_rewrite.ev_action).
	v := fixture.NodeTreeVar(1, 1, 23, 0)
	addOne := fixture.NodeTreeIntOp(551, 23, v, fixture.NodeTreeIntOne)
	gtOne := fixture.NodeTreeIntOp(521, 16, v, fixture.NodeTreeIntOne)
	gtZero := fixture.NodeTreeIntOp(521, 16, v, fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0"))
	trgGtOne := fixture.NodeTreeIntOp(521, 16, fixture.NodeTreeVar(2, 1, 23, 0), fixture.NodeTreeIntOne)
	atomicBody := "((" + fixture.NodeTreeSelect(fixture.NodeTreeIntOne) + "))"
	for _, tc := range []struct {
		query   string
		payload int64
	}{
		{"SELECT pg_column_size(conbin) AS n, pg_column_compression(conbin) AS c, pg_column_toast_chunk_id(conbin) AS k FROM pg_constraint WHERE conrelid='vs_nt_src'::regclass AND conname='vs_nt_chk'", int64(len(gtZero)) + 4},
		{"SELECT pg_column_size(indexprs) AS n, pg_column_compression(indexprs) AS c, pg_column_toast_chunk_id(indexprs) AS k FROM pg_index WHERE indexrelid='vs_nt_idx'::regclass", int64(len(addOne)+2) + 4},
		{"SELECT pg_column_size(indpred) AS n, pg_column_compression(indpred) AS c, pg_column_toast_chunk_id(indpred) AS k FROM pg_index WHERE indexrelid='vs_nt_idx'::regclass", int64(len(gtOne)) + 4},
		{"SELECT pg_column_size(polqual) AS n, pg_column_compression(polqual) AS c, pg_column_toast_chunk_id(polqual) AS k FROM pg_policy WHERE polname='vs_nt_pol'", int64(len(gtOne)) + 4},
		{"SELECT pg_column_size(tgqual) AS n, pg_column_compression(tgqual) AS c, pg_column_toast_chunk_id(tgqual) AS k FROM pg_trigger WHERE tgname='vs_nt_trg'", int64(len(trgGtOne)) + 4},
		{"SELECT pg_column_size(prosqlbody) AS n, pg_column_compression(prosqlbody) AS c, pg_column_toast_chunk_id(prosqlbody) AS k FROM pg_proc WHERE proname='vs_nt_atomic'", int64(len(atomicBody)) + 4},
	} {
		s := fixture.Select(tc.query, []string{"n", "c", "k"}, []string{"INT4", "TEXT", "OID"}, [][]any{{tc.payload, nil, nil}})
		p.Step(t, s)
		p.Step(t, fixture.Prepared(s))
	}

	// Direct pg_type.typdefaultbin on information_schema.time_stamp:
	// PG 18.6 heap-packs the 58-byte payload to 59; native virtual pg_type returns fresh 62.
	// Also verify pg_rewrite.ev_action produces a positive int4 size and NULL compression/chunk.
	for _, b := range p.Backends() {
		t.Run(b.Name+"/catalog_forms", func(t *testing.T) {
			wantTS := int64(62)
			if b.PG {
				wantTS = 59
			}
			tsStep := fixture.Select(
				"SELECT pg_column_size(typdefaultbin) AS n, pg_column_compression(typdefaultbin) AS c, pg_column_toast_chunk_id(typdefaultbin) AS k FROM pg_type WHERE typnamespace='information_schema'::regnamespace AND typname='time_stamp'",
				[]string{"n", "c", "k"},
				[]string{"INT4", "TEXT", "OID"},
				[][]any{{wantTS, nil, nil}},
			)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, tsStep)
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Prepared(tsStep))

			var evSize int64
			var evComp, evChunk sql.NullString
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT pg_column_size(ev_action), pg_column_compression(ev_action), pg_column_toast_chunk_id(ev_action) FROM pg_rewrite WHERE ev_class='vs_nt_view'::regclass").Scan(&evSize, &evComp, &evChunk); err != nil {
				t.Fatal(err)
			}
			if evSize <= 130 || evComp.Valid || evChunk.Valid {
				t.Fatalf("unexpected pg_rewrite ev_action inspection: size=%d comp=%v chunk=%v", evSize, evComp, evChunk)
			}
		})
	}

	// Native Dump -> fresh Driver -> Restore preserves stored pg_node_tree sizes
	// and remints OIDs cleanly.
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal("dump", err)
	}
	freshConnector, err := stuntgres.NewDriver().OpenConnector(t.Name() + "-destination")
	if err != nil {
		t.Fatal(err)
	}
	fresh := sql.OpenDB(freshConnector)
	defer fresh.Close()
	freshRecorded, freshRec := fixture.RecordedNativePool(t, freshConnector)
	// Advance destination OIDs before Restore to force reminting.
	for i := range 3 {
		if _, err := fresh.ExecContext(p.Ctx, fmt.Sprintf("CREATE TABLE vs_nt_pad_%d(x integer)", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := stuntgres.Restore(p.Ctx, fresh, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal("restore", err)
	}
	fixture.RunStep(t, p.Ctx, freshRecorded, freshRec, savedStep)
	fixture.RunStep(t, p.Ctx, freshRecorded, freshRec, fixture.Prepared(savedStep))
}
