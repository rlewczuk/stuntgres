package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceNodeTreeExactRepresentationReplayValues(t *testing.T) {
	p := fixture.NewScenario(t)
	var script string
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for i := range 8 {
				name := fmt.Sprintf("nte_value_padding_%d", i)
				nodeTreeExec(t, p, b, "CREATE TABLE "+name+"(v integer)", "DROP TABLE "+name)
			}
			nodeTreeExec(t, p, b,
				"CREATE TABLE nte_value_source(v integer DEFAULT 1 CONSTRAINT nte_value_check CHECK (v > 0))",
				"CREATE TABLE nte_value_target(v integer)",
				"CREATE TABLE nte_value_alias(v regclass DEFAULT 'nte_value_target'::regclass)",
				"CREATE DOMAIN nte_value_domain AS pg_node_tree",
				"CREATE TYPE nte_value_tuple AS (leaf pg_node_tree)",
				"CREATE TABLE nte_value_saved(v pg_node_tree, tuple nte_value_tuple, leaf nte_value_domain, missing nte_value_domain)",
				"CREATE TABLE nte_value_alias_saved(v pg_node_tree)",
				"CREATE TABLE nte_value_check_saved(v pg_node_tree)")
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_value_saved SELECT adbin, ROW(adbin)::nte_value_tuple, adbin::nte_value_domain, NULL::nte_value_domain FROM pg_attrdef WHERE adrelid='nte_value_source'::regclass", 1))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_value_alias_saved SELECT adbin FROM pg_attrdef WHERE adrelid='nte_value_alias'::regclass", 1))
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO nte_value_check_saved SELECT conbin FROM pg_constraint WHERE conrelid='nte_value_source'::regclass AND conname='nte_value_check'", 1))
			predicate := fixture.NodeTreeIntOp(521, 16, fixture.NodeTreeVar(1, 1, 23, 0), fixture.NodeTreeIntDatum(23, 4, "0 0 0 0 0 0 0 0"))
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT v FROM nte_value_check_saved", &predicate)
			checkPredicate := func(target fixture.Backend, column string) {
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Select("SELECT pg_get_expr(v,'nte_value_source'::regclass::oid) AS expression FROM nte_value_check_saved", []string{"expression"}, []string{"TEXT"}, [][]any{{"(" + column + " > 0)"}}))
			}
			checkPredicate(b, "v")
			payload := fixture.NodeTreeIntOne
			before := fixture.NodeTreeRead(t, p, b, b.DB, "SELECT v FROM nte_value_saved", &payload)
			checkValues := func(target fixture.Backend) {
				fixture.NodeTreeRead(t, p, target, target.DB, "SELECT (tuple).leaf FROM nte_value_saved", &payload)
				fixture.NodeTreeRead(t, p, target, target.DB, "SELECT leaf::pg_node_tree FROM nte_value_saved", &payload)
				fixture.NodeTreeRead(t, p, target, target.DB, "SELECT missing::pg_node_tree FROM nte_value_saved", nil)
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Select("SELECT pg_get_expr(v,0) AS expression FROM nte_value_saved", []string{"expression"}, []string{"TEXT"}, [][]any{{"1"}}))
			}
			aliasPayload := func(target fixture.Backend) int64 {
				var oid int64
				if err := target.DB.QueryRowContext(p.Ctx, "SELECT 'nte_value_target'::regclass::oid").Scan(&oid); err != nil || oid <= 0 || oid > 4294967295 {
					t.Fatal("actual relation identity", oid, err)
				}
				var image [8]string
				for i := range image {
					image[i] = nteSignedByte(byte(uint64(oid) >> (8 * i)))
				}
				released := fixture.NodeTreeIntDatum(2205, 4, strings.Join(image[:], " "))
				fixture.NodeTreeRead(t, p, target, target.DB, "SELECT v FROM nte_value_alias_saved", &released)
				return oid
			}
			checkValues(b)
			sourceOID := aliasPayload(b)
			// Change the live owner after taking its old tree. Exact replay must
			// not substitute the current default of an identical owner name.
			nodeTreeExec(t, p, b, "ALTER TABLE nte_value_source ALTER COLUMN v SET DEFAULT 2")
			checkLogical := func(target fixture.Backend) {
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Select("SELECT pg_get_expr(adbin,adrelid) AS expression FROM pg_attrdef WHERE adrelid='nte_value_source'::regclass", []string{"expression"}, []string{"TEXT"}, [][]any{{"2"}}))
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Select("INSERT INTO nte_value_alias DEFAULT VALUES RETURNING v::text AS alias", []string{"alias"}, []string{"TEXT"}, [][]any{{"nte_value_target"}}))
			}
			if b.PG {
				if script == "" {
					t.Fatal("missing actual emitted SQL")
				}
				nodeTreeExec(t, p, b, "DROP TABLE nte_value_saved, nte_value_alias_saved, nte_value_check_saved, nte_value_source, nte_value_alias, nte_value_target", "DROP TYPE nte_value_tuple", "DROP DOMAIN nte_value_domain")
				if _, err := b.DB.ExecContext(p.Ctx, script); err != nil {
					t.Fatal("PostgreSQL replay of unchanged native Dump", err)
				}
				checkLogical(b)
				// Stock SQL replays the rows with the NULL placeholders.
				// Only the native Restore reader can consume the comment.
				fixture.NodeTreeRead(t, p, b, b.DB, "SELECT v FROM nte_value_saved", nil)
				fixture.NodeTreeRead(t, p, b, b.DB, "SELECT v FROM nte_value_alias_saved", nil)
				return
			}
			retained, err := b.DB.QueryContext(p.Ctx, "SELECT v FROM nte_value_saved")
			if err != nil {
				t.Fatal(err)
			}
			defer retained.Close()
			metadata, err := retained.ColumnTypes()
			if err != nil || len(metadata) != 1 || metadata[0].DatabaseTypeName() != "PG_NODE_TREE" {
				t.Fatal(metadata, err)
			}
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			if dump.Len() == 0 {
				t.Fatal("empty actual tree-value Dump")
			}
			script = dump.String()
			driver := stuntgres.NewDriver()
			connector, err := driver.OpenConnector("node_tree_exact_destination")
			if err != nil {
				t.Fatal(err)
			}
			raw := sql.OpenDB(connector)
			defer raw.Close()
			pool, recorder := fixture.RecordedNativePool(t, connector)
			destination := fixture.Backend{Name: "independent_destination", DB: pool, Recorder: recorder}
			nodeTreeExec(t, p, destination, "CREATE TABLE nte_sentinel(v integer)")
			fixture.RunStep(t, p.Ctx, pool, recorder, fixture.Exec("INSERT INTO nte_sentinel VALUES(77)", 1))
			sentinel := func() {
				fixture.RunStep(t, p.Ctx, pool, recorder, fixture.Select("SELECT v FROM nte_sentinel", []string{"v"}, []string{"INT4"}, [][]any{{int64(77)}}))
			}
			broken := append(bytes.Clone(dump.Bytes()), []byte("\nCREATE TABLE nte_bad(v integer,v integer);")...)
			if err := stuntgres.Restore(p.Ctx, raw, bytes.NewReader(broken)); err == nil {
				t.Fatal("malformed staged tree Restore succeeded")
			}
			sentinel()
			for _, bad := range nodeTreeReplayCorruptions(t, script) {
				if err := stuntgres.Restore(p.Ctx, raw, strings.NewReader(bad)); err == nil {
					t.Fatal("counterfeit staged tree Restore succeeded")
				}
				sentinel()
			}
			readFailure := errors.New("interrupted tree snapshot reader")
			reader := io.MultiReader(strings.NewReader(script), nodeTreeReplayErrorReader{readFailure})
			if err := stuntgres.Restore(p.Ctx, raw, reader); !errors.Is(err, readFailure) {
				t.Fatal("tree Restore hid reader error", err)
			}
			sentinel()
			canceled, cancel := context.WithCancel(p.Ctx)
			cancel()
			if err := stuntgres.Restore(canceled, raw, bytes.NewReader(dump.Bytes())); !errors.Is(err, context.Canceled) {
				t.Fatal("cancellation must remain an ordinary context error", err)
			}
			sentinel()
			if err := stuntgres.Restore(p.Ctx, raw, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal("genuine destination-owned tree Restore", err)
			}
			fixture.NodeTreeRead(t, p, destination, pool, "SELECT v FROM nte_value_saved", &payload)
			checkValues(destination)
			if destinationOID := aliasPayload(destination); destinationOID == sourceOID {
				t.Fatal("restored relation reused source fixture identity")
			}
			checkLogical(destination)
			checkPredicate(destination, "v")
			nodeTreeExec(t, p, destination, "ALTER TABLE nte_value_source RENAME COLUMN v TO renamed")
			checkPredicate(destination, "renamed")
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if !retained.Next() {
				t.Fatal("retained tree disappeared", retained.Err())
			}
			var old string
			if err := retained.Scan(&old); err != nil || old != before {
				t.Fatal("retained predecessor changed", old, before, err)
			}
			if retained.Next() || retained.Err() != nil {
				t.Fatal(retained.Err())
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump.String())); err != nil {
				t.Fatal(err)
			}
			fixture.NodeTreeRead(t, p, b, b.DB, "SELECT v FROM nte_value_saved", &payload)
		})
	}
}

type nodeTreeReplayErrorReader struct{ err error }

func (r nodeTreeReplayErrorReader) Read([]byte) (int, error) { return 0, r.err }

func nodeTreeReplayCorruptions(t *testing.T, script string) []string {
	t.Helper()
	const prefix = "-- stuntgres-domain-null-v1 "
	for _, line := range strings.Split(script, "\n") {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, prefix))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(raw, []byte(`"kind":"exact_tree"`)) {
			continue
		}
		marker := func(raw []byte) string {
			return strings.Replace(script, line, prefix+base64.StdEncoding.EncodeToString(raw), 1)
		}
		var object map[string]any
		if err := json.Unmarshal(raw, &object); err != nil {
			t.Fatal(err)
		}
		cells := object["cells"].([]any)
		cell := cells[0].(map[string]any)
		node := cell["value"].(map[string]any)
		if node["kind"] != "exact_tree" {
			continue
		}
		exact := node["exact_tree"].(map[string]any)
		exact["owner"] = "partition_bound"
		wrongOwner, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		groupOnly := bytes.Replace(raw, []byte(`"kind":"exact_tree"`), []byte(`"kind":"statistics_tree"`), 1)
		duplicate := bytes.Replace(raw, []byte(`"owner":`), []byte(`"owner":"scalar_expression","owner":`), 1)
		unknown := bytes.Replace(raw, []byte(`"owner":`), []byte(`"source_count":123,"owner":`), 1)
		return []string{marker(wrongOwner), marker(groupOnly), marker(duplicate), marker(unknown), marker(raw[:len(raw)-1])}
	}
	t.Fatal("actual Dump did not include a typed tree cell")
	return nil
}
