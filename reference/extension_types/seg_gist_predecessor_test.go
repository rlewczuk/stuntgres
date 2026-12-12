package reference_test

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	segGiSTPriorTable = "seg_before_gist_values"
	segGiSTPriorIndex = "seg_before_gist_i"
)

var segGiSTPriorNames = segGiSTCatalogNames{"seg_before_gist", "gist_seg_ops", "gist_seg_ops"}

// The file is unchanged public Dump output from ec1c32b1b7e70f47fc7ed670ec94b5ee266bf7d6.
// It contains a real scalar-only seg 1.4 installation, relocated from a parked
// installer schema in the emitted script. No current metadata was stripped to
// construct the positive predecessor input.
func TestReferenceSegGiSTPredecessorDump(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "seg_before_gist", "__stuntgres_install_1", "__stuntgres_array_identity")
	image, err := os.ReadFile("testdata/seg-before-gist.sql")
	if err != nil {
		t.Fatal(err)
	}
	queryIntScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		if b.PG {
			// PostgreSQL executes the exact captured script. Native owner and
			// payload directives are ordinary comments to this server.
			if _, err := c.ExecContext(p.Ctx, string(image)); err != nil {
				t.Fatalf("PostgreSQL rejected the genuine parked predecessor SQL: %#v", fixture.ExtractDiagnostic(t, err))
			}
		} else if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(image)); err != nil {
			t.Fatal("native Restore rejected genuine scalar-only Dump:", err)
		}
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		both := func(s fixture.Step) { segIntervalBoth(t, p, b, c, s) }
		run(fixture.Exec("SET search_path TO seg_before_gist,public", 0))
		run(fixture.Select(`SELECT indexrelid::bigint FROM pg_index WHERE indrelid='public.seg_before_gist_values'::regclass::oid`,
			[]string{"indexrelid"}, []string{"INT8"}, nil))
		checkRows := func(t *testing.T) {
			t.Helper()
			both := func(s fixture.Step) { segIntervalBoth(t, p, b, c, s) }
			both(segGiSTDataStep(b, "SELECT id,v FROM public."+segGiSTPriorTable+" ORDER BY id", "v",
				[][]any{{int64(1), ".. 0"}, {int64(2), "~0"}, {int64(3), nil}}))
			both(segIntervalSelect(b, `SELECT id,v && $1::seg_before_gist.seg AS overlap,v = $1::seg_before_gist.seg AS same
				FROM public.seg_before_gist_values ORDER BY id`, []string{"id", "overlap", "same"}, []string{"INT4", "BOOL", "BOOL"},
				[][]any{{int64(1), true, false}, {int64(2), true, false}, {int64(3), nil, nil}}, false, "0"))
			both(segGiSTIDs(b, "SELECT id FROM public.seg_before_gist_values WHERE v = $1::seg_before_gist.seg ORDER BY id", nil, "0"))
		}
		overlap := segGiSTIDs(b, "SELECT id FROM public.seg_before_gist_values WHERE v && $1::seg_before_gist.seg ORDER BY id", []int64{1, 2}, "0")
		checkRows(t)
		both(overlap)
		priorNoIndex := ""
		if !b.PG {
			priorNoIndex = segGiSTDump(t, p)
			segGiSTOwnerRecord(t, priorNoIndex, 26)
		}
		run(fixture.Prepared(fixture.Exec(segGiSTCreateExplicit(segGiSTPriorIndex, "public."+segGiSTPriorTable, "v", "seg_before_gist.gist_seg_ops"), 0)))
		segGiSTPriorNames.familyChecks(both)
		segGiSTPriorNames.indexChecks(both, segGiSTPriorIndex, segGiSTPriorTable, "v", true)
		checkRows(t)
		both(overlap)
		if b.PG {
			return // Owner records have no PostgreSQL meaning.
		}

		current := segGiSTDump(t, p)
		segGiSTOwnerRecord(t, current, 26)
		held := segGiSTHold(t, p, c, overlap.Query)
		defer held.Statement.Close()
		fixture.RunStep(t, p.Ctx, held, b.Recorder, overlap)
		identities := segGiSTPriorNames.indexIDs(t, p, c, segGiSTPriorIndex)
		reject := func(t *testing.T, sqlImage string) {
			t.Helper()
			err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(sqlImage))
			var state interface{ SQLState() string }
			if err == nil || err.Error() != "stuntgres: invalid extension owner metadata" || errors.As(err, &state) {
				t.Fatalf("expected ordinary owner import refusal, got %v", err)
			}
			if segGiSTDump(t, p) != current || !reflect.DeepEqual(segGiSTPriorNames.indexIDs(t, p, c, segGiSTPriorIndex), identities) {
				t.Fatal("failed owner import changed published SQL or index identity")
			}
			checkRows(t)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, overlap)
		}
		for slot := 19; slot < 26; slot++ {
			t.Run(fmt.Sprintf("counted_missing_%d", slot), func(t *testing.T) {
				reject(t, segGiSTOmitOwners(t, current, 26, false, slot, slot+1))
			})
		}
		t.Run("clean_recipe_marked_reused", func(t *testing.T) {
			start, end, fields, _, _ := segGiSTOwnerRecord(t, current, 26)
			fields["declarations"] = json.RawMessage("25")
			reject(t, segGiSTWriteOwnerRecord(t, current, start, end, fields))
		})
		t.Run("uncounted_partial_suffix", func(t *testing.T) {
			reject(t, segGiSTOmitOwners(t, current, 26, true, 25, 26))
		})
		t.Run("uncounted_missing_scalar", func(t *testing.T) {
			reject(t, segGiSTOmitOwners(t, string(image), 19, false, 18, 19))
		})
		t.Run("uncounted_suffix_renamed_after_record", func(t *testing.T) {
			legacy := segGiSTOmitOwners(t, priorNoIndex, 26, true, 19, 26)
			reject(t, legacy+"\nALTER FUNCTION seg_before_gist.gseg_union(internal,internal) RENAME TO gseg_changed_union;\n")
		})
		t.Run("uncounted_suffix_detached_after_record", func(t *testing.T) {
			reject(t, string(image)+"\nALTER EXTENSION seg DROP OPERATOR FAMILY seg_before_gist.gist_seg_ops USING gist;\n")
		})
	})
}

// Only an actual Dump or the checked-in predecessor supplies owner records.
// The independent slots/count checks also stop malformed negatives from
// accidentally testing a parse/SQL error instead of owner authentication.
func segGiSTOwnerRecord(t *testing.T, script string, size int) (int, int, map[string]json.RawMessage, []json.RawMessage, []int) {
	t.Helper()
	start, end, payload := fixture.CatalogExtensionOwnerDirective(t, script, "seg", true)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	wantCount := fmt.Sprint(size)
	if size == 19 {
		wantCount = "" // The genuine scalar-only image is uncounted.
	}
	if count := string(fields["declarations"]); count != wantCount {
		t.Fatalf("owner declaration count %q want %q", count, wantCount)
	}
	var members []json.RawMessage
	if err := json.Unmarshal(fields["members"], &members); err != nil {
		t.Fatal(err)
	}
	seen := make([]bool, size)
	slots := make([]int, len(members))
	for i, member := range members {
		var m struct {
			Declaration *int   `json:"declaration"`
			Extension   string `json:"extension"`
		}
		if err := json.Unmarshal(member, &m); err != nil {
			t.Fatal(err)
		}
		if m.Extension != "seg" {
			t.Fatalf("unexpected member ownership in complete recipe: %s", member)
		}
		slots[i] = -1 // The genuine generated array has no recipe slot.
		if m.Declaration != nil {
			slot := *m.Declaration
			if slot < 0 || slot >= size || seen[slot] {
				t.Fatalf("duplicate or out-of-range recipe slot %d", slot)
			}
			slots[i], seen[slot] = slot, true
		}
	}
	for slot, present := range seen {
		if !present {
			t.Fatalf("complete owner record missing slot %d", slot)
		}
	}
	if len(members) != size+1 {
		t.Fatalf("owner members %d want %d recipe slots plus array", len(members), size)
	}
	return start, end, fields, members, slots
}

func segGiSTOmitOwners(t *testing.T, script string, size int, uncount bool, from, to int) string {
	t.Helper()
	start, end, fields, members, slots := segGiSTOwnerRecord(t, script, size)
	if uncount {
		delete(fields, "declarations")
	}
	var kept []json.RawMessage
	for i, member := range members {
		if slots[i] < from || slots[i] >= to {
			kept = append(kept, member)
		}
	}
	if len(members)-len(kept) != to-from {
		t.Fatal("fixture did not remove exactly the targeted owner records")
	}
	var err error
	if fields["members"], err = json.Marshal(kept); err != nil {
		t.Fatal(err)
	}
	return segGiSTWriteOwnerRecord(t, script, start, end, fields)
}

func segGiSTWriteOwnerRecord(t *testing.T, script string, start, end int, fields map[string]json.RawMessage) string {
	t.Helper()
	payload, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return script[:start] + "-- stuntgres-extension-owners-v3 " + base64.StdEncoding.EncodeToString(payload) + script[end:]
}
