package reference_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceSegGiSTFamilyReplay(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reused bool
	}{
		{"extension_owned", false},
		{"preexisting", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture.SchemaReferenceCleanup(t, "__stuntgres_install_1", "__stuntgres_array_identity")
			var emitted string
			segGiSTScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				n := segGiSTOriginal
				run := func(s fixture.Step) { segIntervalBoth(t, p, b, c, s) }
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE SCHEMA seg_idx", 0))
				var preexisting int64
				if tc.reused {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE OPERATOR FAMILY seg_idx.gist_seg_ops USING gist", 0))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(`CREATE OPERATOR seg_idx.=== (LEFTARG=integer,RIGHTARG=integer,FUNCTION=pg_catalog.int4eq)`, 0))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(`ALTER OPERATOR FAMILY seg_idx.gist_seg_ops USING gist ADD OPERATOR 11 seg_idx.===(integer,integer)`, 0))
					if err := c.QueryRowContext(p.Ctx, "SELECT "+n.family()+"::bigint").Scan(&preexisting); err != nil || preexisting <= 0 {
						t.Fatalf("preexisting GiST family identity: %d (%v)", preexisting, err)
					}
				}
				for _, step := range []fixture.Step{
					fixture.Exec("CREATE EXTENSION seg WITH SCHEMA seg_idx", 0),
					fixture.Exec(segGiSTPath, 0),
					fixture.Exec("CREATE TABLE "+segGiSTTable+"(id integer NOT NULL,s seg_idx.seg)", 0),
					fixture.Exec("INSERT INTO "+segGiSTTable+" VALUES (1,'.. 0'),(2,'~0'),(3,NULL)", 3),
					fixture.Prepared(fixture.Exec(segGiSTDefault, 0)),
				} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
				}
				ids := n.indexIDs(t, p, c, segGiSTIndex)
				if tc.reused && ids["family"] != preexisting {
					t.Fatal("extension replaced the preexisting operator family", preexisting, ids)
				}
				checkIdentity := func() {
					t.Helper()
					n.indexIDs(t, p, c, segGiSTIndex)
					classLink := `SELECT opcfamily=`+n.family()+` AS family, EXISTS (SELECT 1 FROM pg_depend WHERE classid=2753 AND objid=`+n.family()+` AND refclassid=3079 AND refobjid=`+n.extension()+` AND deptype='e') AS family_member FROM pg_opclass WHERE oid=`+n.class()
					run(fixture.Select(classLink, []string{"family", "family_member"}, []string{"BOOL", "BOOL"}, [][]any{{true, !tc.reused}}))
				}
				checkIdentity()
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER OPERATOR FAMILY seg_idx.gist_seg_ops USING gist DROP OPERATOR 3(seg_idx.seg,seg_idx.seg)", 0))
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(fixture.Exec("ALTER OPERATOR FAMILY seg_idx.gist_seg_ops USING gist ADD OPERATOR 9 seg_idx.&&(seg_idx.seg,seg_idx.seg)", 0)))
				if tc.reused {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER OPERATOR FAMILY seg_idx.gist_seg_ops USING gist RENAME TO seg_saved_family", 0))
					n.familyName = "seg_saved_family"
					if current := n.indexIDs(t, p, c, segGiSTIndex); current["family"] != ids["family"] || current["class"] != ids["class"] {
						t.Fatal("rename created a different family or class", ids, current)
					}
				}
				strategies := [][]any{{int64(1), "<<"}, {int64(2), "&<"}, {int64(4), "&>"}, {int64(5), ">>"}, {int64(6), "="}, {int64(7), "@>"}, {int64(8), "<@"}, {int64(9), "&&"}}
				if tc.reused {
					strategies = append(strategies, []any{int64(11), "==="})
				}
				rows := [][]any{{int64(1), ".. 0"}, {int64(2), "~0"}, {int64(3), nil}}
				probe := segGiSTFilter(b, "&&", "0", 1, 2)
				check := func() {
					t.Helper()
					checkIdentity()
					run(fixture.Select(`SELECT a.amopstrategy::integer AS strategy,o.oprname FROM
						(SELECT * FROM pg_amop WHERE amopfamily=`+n.family()+`) a
						JOIN pg_operator o ON o.oid=a.amopopr ORDER BY a.amopstrategy`, []string{"strategy", "oprname"}, []string{"INT4", "NAME"}, strategies))
					run(fixture.Select(`SELECT amoppurpose,amoplefttype=`+n.segType()+` AS lhs,amoprighttype=`+n.segType()+` AS rhs,amopsortfamily::integer AS sort
						FROM pg_amop WHERE amopfamily=`+n.family()+` AND amopstrategy=9`, []string{"amoppurpose","lhs","rhs","sort"},
						[]string{"CHAR","BOOL","BOOL","INT4"}, [][]any{{"s",true,true,int64(0)}}))
					n.supportChecks(run, "(SELECT extowner FROM pg_extension WHERE oid="+n.extension()+")")
					run(segGiSTDataStep(b, segGiSTData, "s", rows))
					run(probe)
					run(segGiSTFilter(b, "&&", nil))
				}
				check()
				if !tc.reused {
					// The same natural strategy key now names a different operator.
					// Replay must drop both displaced stock rows before adding this one.
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER OPERATOR FAMILY seg_idx.gist_seg_ops USING gist DROP OPERATOR 6(seg_idx.seg,seg_idx.seg)", 0))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER OPERATOR FAMILY seg_idx.gist_seg_ops USING gist ADD OPERATOR 3 seg_idx.=(seg_idx.seg,seg_idx.seg)", 0))
					strategies = [][]any{{int64(1), "<<"}, {int64(2), "&<"}, {int64(3), "="}, {int64(4), "&>"}, {int64(5), ">>"}, {int64(7), "@>"}, {int64(8), "<@"}, {int64(9), "&&"}}
					check()
					// Unlike the explicit strategy removal above, retirement of
					// this seeded operator automatically removes its family row.
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER EXTENSION seg DROP OPERATOR seg_idx.<<(seg_idx.seg,seg_idx.seg)", 0))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP OPERATOR seg_idx.<<(seg_idx.seg,seg_idx.seg)", 0))
					strategies = strategies[1:]
					check()
				}
				writeCheck := func() {
					t.Helper()
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(fixture.Exec("INSERT INTO "+segGiSTTable+" VALUES (4,'0 ..')", 1)))
					run(segGiSTFilter(b, "&&", "0", 1, 2, 4))
				}
				if !b.PG {
					emitted = segGiSTDump(t, p)
					if tc.reused {
						segGiSTRejectReusedOwnerImages(t, p, emitted, n, check)
					}
					if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
						t.Fatal(err)
					}
					if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(emitted)); err != nil {
						t.Fatal(err)
					}
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(segGiSTPath, 0))
					check()
					if redump := segGiSTDump(t, p); redump != emitted {
						t.Fatal("family replay changed canonical Dump bytes")
					}
					writeCheck()
				}
				beforeDrop := n.indexIDs(t, p, c, segGiSTIndex)["family"]
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP EXTENSION seg CASCADE", 0))
				var family sql.NullInt64
				if err := c.QueryRowContext(p.Ctx, "SELECT "+n.family()+"::bigint").Scan(&family); err != nil || family.Valid != tc.reused || family.Valid && family.Int64 != beforeDrop {
					t.Fatalf("extension drop changed ordinary family ownership: %v (%v)", family, err)
				}
				if b.PG && emitted != "" {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP TABLE "+segGiSTTable, 0))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP SCHEMA seg_idx CASCADE", 0))
					if _, err := c.ExecContext(p.Ctx, emitted); err != nil {
						t.Fatalf("PostgreSQL rejected native edited-family Dump SQL: %#v", fixture.ExtractDiagnostic(t, err))
					}
					// Refresh planner stats after Dump's CREATE INDEX + INSERT replay:
					// PostgreSQL's gseg_consistent returns false for intentionally relocated
					// strategy 9 if an unanalyzed zero-tuple table picks an index scan.
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ANALYZE "+segGiSTTable, 0))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(segGiSTPath, 0))
					check()
					writeCheck()
				}
			})
		})
	}
}

func segGiSTRejectReusedOwnerImages(t *testing.T, p *fixture.Pair, emitted string, names segGiSTCatalogNames, check func()) {
	t.Helper()
	for _, mode := range []string{"clean count", "uncounted", "forged family declaration"} {
		start, end, fields, members, _ := segGiSTOwnerRecord(t, emitted, 25)
		switch mode {
		case "clean count":
			fields["declarations"] = json.RawMessage("26")
		case "uncounted":
			delete(fields, "declarations")
		case "forged family declaration":
			member, err := json.Marshal(map[string]any{
				"kind": "operator_family", "schema": names.schema, "name": names.familyName, "signature": "gist",
				"version":"1.4", "extension":"seg", "owner":"postgres", "declaration":25,
			})
			if err != nil {
				t.Fatal(err)
			}
			fields["declarations"] = json.RawMessage("26")
			fields["members"], err = json.Marshal(append(members, member))
			if err != nil {
				t.Fatal(err)
			}
		}
		bad := segGiSTWriteOwnerRecord(t, emitted, start, end, fields)
		err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad))
		var state interface{ SQLState() string }
		if err == nil || err.Error() != "stuntgres: invalid extension owner metadata" || errors.As(err, &state) {
			t.Fatalf("%s: expected ordinary owner import refusal, got %v", mode, err)
		}
		if current := segGiSTDump(t, p); current != emitted {
			t.Fatalf("%s: failed owner import changed published Dump", mode)
		}
		check()
	}
}
