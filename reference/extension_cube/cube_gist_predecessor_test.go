package reference_test

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// cube-before-gist.sql is unchanged Dump output from integration base
// 4af63b62c1b148991c6748ce14e3830ad432b345, with a relocated cube installation,
// three rows (including NULL), and an explicit B-tree cube_ops index.
func TestReferenceCubeGiSTPredecessorDump(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		overlap    bool
	}{
		{"stock", "testdata/cube-before-gist.sql", true},
		{"dropped_overlap", "testdata/cube-before-gist-no-overlap.sql", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testCubeGiSTPredecessor(t, tc.file, tc.overlap)
		})
	}
}

func testCubeGiSTPredecessor(t *testing.T, file string, overlap bool) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "cube_before_gist")
	image, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cubeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		if b.PG {
			if _, err := c.ExecContext(p.Ctx, string(image)); err != nil {
				t.Fatal("PostgreSQL rejected predecessor Dump:", err)
			}
		} else if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(image)); err != nil {
			t.Fatal("native Restore rejected predecessor Dump:", err)
		}
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		run(fixture.Exec("SET search_path TO cube_before_gist,public", 0))
		classes := fixture.Select(`SELECT a.amname,k.opcname,k.opcnamespace='cube_before_gist'::regnamespace AS correct_schema,
			k.opcintype='cube_before_gist.cube'::regtype AS correct_type
			FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid JOIN pg_am a ON a.oid=r.relam
			JOIN pg_opclass k ON k.oid=i.indclass[0] WHERE i.indrelid='public.cube_gist_prior'::regclass
			ORDER BY a.amname`, []string{"amname", "opcname", "correct_schema", "correct_type"},
			[]string{"NAME", "NAME", "BOOL", "BOOL"}, [][]any{{"btree", "cube_ops", true, true}})
		run(classes)
		data := fixture.CubeSelect(b, "SELECT id,v FROM public.cube_gist_prior ORDER BY id",
			[]string{"id", "v"}, [][]any{{int64(1), "(0, 0)"}, {int64(2), "(3, 4)"}, {int64(3), nil}})
		cubeSpatialBoth(t, p, b, c, data)
		var operators [][]any
		if overlap {
			operators = [][]any{{"&&"}}
		}
		run(fixture.Select(`SELECT oprname FROM pg_operator WHERE oprnamespace='cube_before_gist'::regnamespace AND oprname='&&'
			AND oprleft='cube_before_gist.cube'::regtype AND oprright=oprleft`, []string{"oprname"}, []string{"NAME"}, operators))
		run(fixture.Prepared(fixture.Exec("CREATE INDEX cube_gist_migrated_i ON public.cube_gist_prior USING gist(v cube_before_gist.gist_cube_ops)", 0)))
		classes.Rows = append(classes.Rows, []any{"gist", "gist_cube_ops", true, true})
		run(classes)
		const family = `(SELECT k.opcfamily FROM pg_index i JOIN pg_opclass k ON k.oid=i.indclass[0]
			WHERE i.indexrelid='public.cube_gist_migrated_i'::regclass)`
		run(fixture.Select("SELECT opfname,opfmethod=783 AS method,opfnamespace='cube_before_gist'::regnamespace AS correct_schema FROM pg_opfamily WHERE oid="+family,
			[]string{"opfname", "method", "correct_schema"}, []string{"NAME", "BOOL", "BOOL"}, [][]any{{"gist_cube_ops", true, true}}))
		cubeGiSTFamilyBindings(run, "cube_before_gist", family, overlap)
		nearest := cubeSpatialSelect(b, "SELECT id,v <-> $1::cube_before_gist.cube AS score FROM public.cube_gist_prior ORDER BY score,id",
			[]string{"id", "score"}, []string{"INT4", "FLOAT8"}, [][]any{{int64(1), float64(0)}, {int64(2), float64(5)}, {int64(3), nil}}, "(0,0)")
		cubeSpatialBoth(t, p, b, c, nearest)
		if b.PG || !overlap {
			return // Native owner-comment negatives below start from the complete recipe.
		}
		current := cubeGiSTControlDump(t, p)
		for _, tc := range []struct {
			name, image, suffix string
			size, firstOmit     int
			forgetSize          bool
		}{
			{name: "missing_current_tail", image: current, size: 56, firstOmit: 48},
			{name: "partial_new_members_in_unversioned_record", image: current, size: 56, firstOmit: 55, forgetSize: true},
			{name: "missing_predecessor_member", image: string(image), size: 48, firstOmit: 47},
			{name: "changed_omitted_member", image: string(image),
				suffix: "\nALTER EXTENSION cube DROP OPERATOR FAMILY cube_before_gist.gist_cube_ops USING gist;\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				bad := tc.image
				if tc.firstOmit != 0 {
					bad = cubeGiSTIncompleteOwners(t, bad, tc.size, tc.firstOmit, tc.forgetSize)
				}
				bad += tc.suffix
				err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad))
				if err == nil || err.Error() != "stuntgres: invalid extension owner metadata" {
					t.Fatalf("malformed ownership was not rejected: %v", err)
				}
				if after := cubeGiSTControlDump(t, p); after != current {
					t.Fatal("failed owner import modified the published snapshot")
				}
				run(classes)
				run(fixture.Prepared(nearest))
			})
		}
	})
}

func cubeGiSTIncompleteOwners(t *testing.T, image string, size, firstOmit int, forgetSize bool) string {
	t.Helper()
	const prefix = "-- stuntgres-extension-owners-v3 "
	lines := strings.Split(image, "\n")
	for i, line := range lines {
		encoded, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["name"]) != `"cube"` {
			continue
		}
		count, hasCount := fields["declarations"]
		if size == 56 && string(count) != "56" || size == 48 && hasCount {
			t.Fatalf("unexpected cube recipe count for source size %d: %s", size, count)
		}
		if forgetSize {
			delete(fields, "declarations")
		}
		var members []json.RawMessage
		if err := json.Unmarshal(fields["members"], &members); err != nil {
			t.Fatal(err)
		}
		kept := members[:0]
		for _, member := range members {
			var identity struct {
				Declaration *int `json:"declaration"`
			}
			if err := json.Unmarshal(member, &identity); err != nil {
				t.Fatal(err)
			}
			if identity.Declaration == nil || *identity.Declaration < firstOmit {
				kept = append(kept, member)
			}
		}
		if len(members)-len(kept) != size-firstOmit {
			t.Fatal("fixture did not remove exactly the targeted declaration suffix")
		}
		fields["members"], err = json.Marshal(kept)
		if err != nil {
			t.Fatal(err)
		}
		data, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		lines[i] = prefix + base64.StdEncoding.EncodeToString(data)
		return strings.Join(lines, "\n")
	}
	t.Fatal("cube owner record missing from current Dump")
	return ""
}
