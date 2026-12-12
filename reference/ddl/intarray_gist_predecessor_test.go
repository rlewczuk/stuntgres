package reference_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// The fixture is unchanged native Dump output from f522c397b14d2cd5f24b5884a0fd7278b7a8343f.
// It predates both intarray index families and has a relocated 1.5 installation,
// an integer[] column and an installed query_int column.
func TestReferenceIntarrayGiSTPredecessorDump(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "ia_before_indexes")
	image, err := os.ReadFile("testdata/intarray-before-indexes.sql")
	if err != nil {
		t.Fatal(err)
	}
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			if !b.PG {
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(image)); err != nil {
					t.Fatalf("restore pre-GiST native dump: %v", err)
				}
			}
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if b.PG {
				if _, err := c.ExecContext(p.Ctx, string(image)); err != nil {
					t.Fatalf("replay pre-GiST native SQL on PostgreSQL: %v", err)
				}
			}
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			data := fixture.Select(`SELECT id,a::text AS a,q::text AS q FROM ia_before_indexes_seed ORDER BY id`,
				[]string{"id", "a", "q"}, []string{"INT4", "TEXT", "TEXT"},
				[][]any{{int64(1), "{1,2,2}", "1 & !3"}, {int64(2), "{}", "!2"}, {int64(3), nil, nil}})
			run(data)
			run(fixture.Prepared(data))
			run(fixture.Prepared(fixture.Exec(`CREATE INDEX ia_before_r ON ia_before_indexes_seed USING gist(a)`, 0)))
			run(fixture.Prepared(fixture.Exec(`CREATE INDEX ia_before_s ON ia_before_indexes_seed USING gist(a ia_before_indexes.gist__intbig_ops(siglen=1))`, 0)))
			classes := fixture.Select(`SELECT c.relname,k.opcname,n.nspname FROM pg_index i
				JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_opclass k ON k.oid=i.indclass[0]
				JOIN pg_namespace n ON n.oid=k.opcnamespace WHERE i.indrelid='ia_before_indexes_seed'::regclass ORDER BY c.relname`,
				[]string{"relname", "opcname", "nspname"}, []string{"NAME", "NAME", "NAME"},
				[][]any{{"ia_before_r", "gist__int_ops", "ia_before_indexes"}, {"ia_before_s", "gist__intbig_ops", "ia_before_indexes"}})
			run(classes)
			match := fixture.Select(`SELECT id FROM ia_before_indexes_seed WHERE a OPERATOR(ia_before_indexes.@@) q ORDER BY id`,
				[]string{"id"}, []string{"INT4"}, [][]any{{int64(1)}, {int64(2)}})
			run(match)
			run(fixture.Prepared(match))
			if b.PG {
				return // Owner markers are consumed only by native Restore.
			}
			current := fixture.ExtensionDump(t, p.Ctx, p.Native)
			for _, tc := range []struct {
				name, source, omitted string
				current, stripCount   bool
			}{
				{"missing_original", string(image), "~~", false, false},
				{"missing_current", current, "g_intbig_options", true, false},
				{"unmarked_partial_suffix", current, "g_intbig_options", true, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					bad := intarrayGiSTWithoutDeclaration(t, tc.source, tc.omitted, tc.current, tc.stripCount)
					err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad))
					if err == nil || err.Error() != "stuntgres: invalid extension owner metadata" {
						t.Fatalf("malformed owner record was not rejected: %v", err)
					}
					if after := fixture.ExtensionDump(t, p.Ctx, p.Native); after != current {
						t.Fatal("failed restore changed the published dump")
					}
				})
			}
			run(classes)
			run(data)
		})
	}
}

func intarrayGiSTWithoutDeclaration(t *testing.T, source, omitted string, current, stripCount bool) string {
	t.Helper()
	const prefix = "-- stuntgres-extension-owners-v3 "
	lines := strings.Split(source, "\n")
	for i, line := range lines {
		encoded, ok := strings.CutPrefix(line, prefix)
		if !ok {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["name"]) != `"intarray"` {
			continue
		}
		_, hasCount := fields["declarations"]
		if hasCount != current {
			t.Fatalf("wrong owner marker shape for declaration %q: %s", omitted, fields["declarations"])
		}
		if stripCount {
			delete(fields, "declarations")
		}
		var members []json.RawMessage
		if err := json.Unmarshal(fields["members"], &members); err != nil {
			t.Fatal(err)
		}
		count := len(members)
		kept := members[:0]
		for _, member := range members {
			var identity struct {
				Declaration *int   `json:"declaration"`
				Name        string `json:"name"`
			}
			if err := json.Unmarshal(member, &identity); err != nil {
				t.Fatal(err)
			}
			if identity.Declaration == nil || identity.Name != omitted {
				kept = append(kept, member)
			}
		}
		if len(kept) != count-1 {
			t.Fatalf("declaration %q was not removed exactly once", omitted)
		}
		fields["members"], err = json.Marshal(kept)
		if err != nil {
			t.Fatal(err)
		}
		raw, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		lines[i] = prefix + base64.StdEncoding.EncodeToString(raw)
		return strings.Join(lines, "\n")
	}
	t.Fatal("intarray owner record not found")
	return ""
}
