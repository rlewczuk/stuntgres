package reference_test

import (
	"bytes"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceVectorExtension(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			// lib/pq reports an empty driver type name for user-defined types, while
			// native reports the catalog type name; the semantic family stays explicit.
			vectorSelect := func(q string, columns, families []string, rows [][]any, args ...any) fixture.Step {
				s := fixture.Select(q, columns, families, rows, args...)
				if b.PG {
					s.Types = append([]string(nil), families...)
					for i, family := range families {
						switch family {
						case "VECTOR", "HALFVEC", "SPARSEVEC", "_VECTOR", "_HALFVEC", "_SPARSEVEC":
							s.Types[i] = ""
						}
					}
				}
				s.RawTypes = append([]string(nil), families...)
				return s
			}

			run(fixture.Select("SELECT name,default_version,installed_version FROM pg_available_extensions WHERE name='vector'", []string{"name", "default_version", "installed_version"}, []string{"NAME", "TEXT", "TEXT"}, [][]any{{"vector", "0.8.7", nil}}))
			run(fixture.Select("SELECT name,version,superuser,trusted,relocatable FROM pg_available_extension_versions WHERE name='vector'", []string{"name", "version", "superuser", "trusted", "relocatable"}, []string{"NAME", "TEXT", "BOOL", "BOOL", "BOOL"}, [][]any{{"vector", "0.8.7", true, false, true}}))
			run(fixture.Exec("CREATE EXTENSION vector", 0))
			run(fixture.Select("SELECT extversion,extrelocatable FROM pg_extension WHERE extname='vector'", []string{"extversion", "extrelocatable"}, []string{"TEXT", "BOOL"}, [][]any{{"0.8.7", true}}))
			run(fixture.Select("SELECT t.typname,t.typlen,t.typbyval,t.typalign,t.typstorage,t.typcategory,t.typelem=0 AS scalar FROM pg_type t WHERE t.oid IN ('vector'::regtype,'halfvec'::regtype,'sparsevec'::regtype) ORDER BY t.typname", []string{"typname", "typlen", "typbyval", "typalign", "typstorage", "typcategory", "scalar"}, []string{"NAME", "INT2", "BOOL", "CHAR", "CHAR", "CHAR", "BOOL"}, [][]any{{"halfvec", int64(-1), false, "i", "e", "U", true}, {"sparsevec", int64(-1), false, "i", "e", "U", true}, {"vector", int64(-1), false, "i", "e", "U", true}}))
			run(fixture.Select("SELECT t.typname,t.typelem=('vector'::regtype)::oid OR t.typelem=('halfvec'::regtype)::oid OR t.typelem=('sparsevec'::regtype)::oid AS companion FROM pg_type t WHERE t.oid IN ('_vector'::regtype,'_halfvec'::regtype,'_sparsevec'::regtype) ORDER BY t.typname", []string{"typname", "companion"}, []string{"NAME", "BOOL"}, [][]any{{"_halfvec", true}, {"_sparsevec", true}, {"_vector", true}}))
			run(fixture.Select("SELECT format_type('vector'::regtype,3),format_type('halfvec'::regtype,3),format_type('sparsevec'::regtype,3),format_type('vector'::regtype,-1)", []string{"format_type", "format_type", "format_type", "format_type"}, []string{"TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{{"vector(3)", "halfvec(3)", "sparsevec(3)", "vector"}}))

			run(fixture.Exec("CREATE TABLE vec_demo (v vector(3), hv halfvec(3), sv sparsevec(3), va vector(3)[], hva halfvec[], sva sparsevec[])", 0))
			run(fixture.Select("SELECT a.attname,a.atttypmod,format_type(a.atttypid,a.atttypmod) AS column_type FROM pg_attribute a WHERE a.attrelid='vec_demo'::regclass AND a.attnum>0 ORDER BY a.attnum", []string{"attname", "atttypmod", "column_type"}, []string{"NAME", "INT4", "TEXT"}, [][]any{{"v", int64(3), "vector(3)"}, {"hv", int64(3), "halfvec(3)"}, {"sv", int64(3), "sparsevec(3)"}, {"va", int64(3), "vector(3)[]"}, {"hva", int64(-1), "halfvec[]"}, {"sva", int64(-1), "sparsevec[]"}}))
			run(fixture.Select("SELECT column_name,data_type,udt_name,udt_schema FROM information_schema.columns WHERE table_name='vec_demo' ORDER BY ordinal_position", []string{"column_name", "data_type", "udt_name", "udt_schema"}, []string{"NAME", "VARCHAR", "NAME", "NAME"}, [][]any{{"v", "USER-DEFINED", "vector", "public"}, {"hv", "USER-DEFINED", "halfvec", "public"}, {"sv", "USER-DEFINED", "sparsevec", "public"}, {"va", "ARRAY", "_vector", "public"}, {"hva", "ARRAY", "_halfvec", "public"}, {"sva", "ARRAY", "_sparsevec", "public"}}))

			run(fixture.Exec(`INSERT INTO vec_demo(v,hv,sv,va,hva,sva) VALUES ('[1,2,3]','[1,2,3]','{1:1,3:2}/3','{"[1,2,3]"}','{"[1,2,3]"}','{"{1:1,3:2}/3"}')`, 1))
			run(vectorSelect("SELECT v,hv,sv,va,hva,sva FROM vec_demo", []string{"v", "hv", "sv", "va", "hva", "sva"}, []string{"VECTOR", "HALFVEC", "SPARSEVEC", "_VECTOR", "_HALFVEC", "_SPARSEVEC"}, [][]any{{"[1,2,3]", "[1,2,3]", "{1:1,3:2}/3", `{"[1,2,3]"}`, `{"[1,2,3]"}`, `{"{1:1,3:2}/3"}`}}))
			run(fixture.Prepared(fixture.Select("SELECT v::text,hv::text,sv::text,va::text,hva::text,sva::text FROM vec_demo", []string{"v", "hv", "sv", "va", "hva", "sva"}, []string{"TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{{"[1,2,3]", "[1,2,3]", "{1:1,3:2}/3", `{"[1,2,3]"}`, `{"[1,2,3]"}`, `{"{1:1,3:2}/3"}`}})))
			run(vectorSelect("SELECT '[1,2,3]'::vector(3) AS v, '[1,2,3]'::halfvec(3) AS hv, '{1:1,3:2}/3'::sparsevec(3) AS sv", []string{"v", "hv", "sv"}, []string{"VECTOR", "HALFVEC", "SPARSEVEC"}, [][]any{{"[1,2,3]", "[1,2,3]", "{1:1,3:2}/3"}}))
			run(vectorSelect("SELECT '[1.0001]'::halfvec AS rounded, '[0.1]'::vector AS short, '{3:2,1:1}/3'::sparsevec AS sorted, '[33554448]'::vector AS endpoint", []string{"rounded", "short", "sorted", "endpoint"}, []string{"HALFVEC", "VECTOR", "SPARSEVEC", "VECTOR"}, [][]any{{"[1]", "[0.1]", "{1:1,3:2}/3", "[3.3554448e+07]"}}))
			run(fixture.Prepared(fixture.Exec("INSERT INTO vec_demo(v,hv,sv,va,hva,sva) VALUES ($1,$2,$3,$4,$5,$6)", 1, "[4,5,6]", "[4,5,6]", "{1:1}/3", `{"[4,5,6]"}`, `{"[4,5,6]"}`, `{"{1:1}/3"}`)))
			extended := vectorSelect("SELECT v::text,hv::text,sv::text,va::text,hva::text,sva::text FROM vec_demo", []string{"v", "hv", "sv", "va", "hva", "sva"}, []string{"TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{
				{"[1,2,3]", "[1,2,3]", "{1:1,3:2}/3", `{"[1,2,3]"}`, `{"[1,2,3]"}`, `{"{1:1,3:2}/3"}`},
				{"[4,5,6]", "[4,5,6]", "{1:1}/3", `{"[4,5,6]"}`, `{"[4,5,6]"}`, `{"{1:1}/3"}`},
			})
			extended.Bag = true
			run(extended)

			run(fixture.Exec("CREATE TABLE vec_copy (id integer, v vector(3), hv halfvec(3), sv sparsevec(3), va vector(3)[])", 0))
			copyConn, err := fixture.CopyScenarioPool(t, p, b.PG, "", "").Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer copyConn.Close()
			copyText := "1\t[1,2,3]\t[1,2,3]\t{1:1,3:2}/3\t{\"[1,2,3]\"}\n2\t[4,5,6]\t[4.5,5.5,6.5]\t{}/3\t{}\n"
			result, err := fixture.CopyFrom(p.Ctx, copyConn, b.PG, "COPY vec_copy (id,v,hv,sv,va) FROM STDIN", strings.NewReader(copyText))
			if err != nil || result.Count != 2 {
				t.Fatal("copy from", result, err)
			}
			var copied bytes.Buffer
			result, err = fixture.CopyTo(p.Ctx, copyConn, b.PG, "COPY (SELECT id,v,hv,sv,va FROM vec_copy ORDER BY id) TO STDOUT", &copied)
			if err != nil || result.Count != 2 {
				t.Fatal("copy to", result, err)
			}
			if copied.String() != copyText {
				t.Fatalf("copy text %q want %q", copied.String(), copyText)
			}
			run(vectorSelect("SELECT id,v,hv,sv,va FROM vec_copy ORDER BY id", []string{"id", "v", "hv", "sv", "va"}, []string{"INT4", "VECTOR", "HALFVEC", "SPARSEVEC", "_VECTOR"}, [][]any{
				{int64(1), "[1,2,3]", "[1,2,3]", "{1:1,3:2}/3", `{"[1,2,3]"}`},
				{int64(2), "[4,5,6]", "[4.5,5.5,6.5]", "{}/3", `{}`},
			}))

			run(fixture.ImplicitError("INSERT INTO vec_demo(v) VALUES ('[1,2]')", fixture.ControlsReferenceDiagnostic("22000", "expected 3 dimensions, not 2")))
			run(fixture.ImplicitError("INSERT INTO vec_demo(hv) VALUES ('[1,2]')", fixture.ControlsReferenceDiagnostic("22000", "expected 3 dimensions, not 2")))
			run(fixture.ImplicitError("INSERT INTO vec_demo(sv) VALUES ('{1:1}/2')", fixture.ControlsReferenceDiagnostic("22000", "expected 3 dimensions, not 2")))

			var notices []fixture.Diagnostic
			_, noticeConn, noticeRecorder := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			fixture.RunStep(t, p.Ctx, noticeConn, noticeRecorder, fixture.Exec("CREATE EXTENSION IF NOT EXISTS vector", 0))
			notice := fixture.Diagnostic{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "42710", Message: `extension "vector" already exists, skipping`}
			if len(notices) != 1 || notices[0] != notice {
				t.Fatalf("notices %#v want %#v", notices, notice)
			}

			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				for _, declaration := range []string{`"public"."vector"(3)`, `"public"."halfvec"(3)`, `"public"."sparsevec"(3)`, `"public"."vector"(3)[]`} {
					if !strings.Contains(dump.String(), declaration) {
						t.Fatalf("dump lacks %s:\n%s", declaration, dump.String())
					}
				}
				if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
					t.Fatal(err)
				}
				run(fixture.Select("SELECT a.attname,a.atttypmod,format_type(a.atttypid,a.atttypmod) AS column_type FROM pg_attribute a WHERE a.attrelid='vec_demo'::regclass AND a.attnum>0 ORDER BY a.attnum", []string{"attname", "atttypmod", "column_type"}, []string{"NAME", "INT4", "TEXT"}, [][]any{{"v", int64(3), "vector(3)"}, {"hv", int64(3), "halfvec(3)"}, {"sv", int64(3), "sparsevec(3)"}, {"va", int64(3), "vector(3)[]"}, {"hva", int64(-1), "halfvec[]"}, {"sva", int64(-1), "sparsevec[]"}}))
				restored := fixture.Select("SELECT v::text,hv::text,sv::text FROM vec_demo", []string{"v", "hv", "sv"}, []string{"TEXT", "TEXT", "TEXT"}, [][]any{{"[1,2,3]", "[1,2,3]", "{1:1,3:2}/3"}, {"[4,5,6]", "[4,5,6]", "{1:1}/3"}})
				restored.Bag = true
				run(restored)
			}

			run(fixture.Exec("DROP TABLE vec_copy", 0))
			run(fixture.Exec("DROP TABLE vec_demo", 0))
			run(fixture.Exec("DROP EXTENSION vector", 0))
			run(fixture.Select("SELECT extname FROM pg_extension WHERE extname='vector'", []string{"extname"}, []string{"NAME"}, [][]any{}))
			run(fixture.Select("SELECT typname FROM pg_type WHERE typname IN ('vector','halfvec','sparsevec','_vector','_halfvec','_sparsevec')", []string{"typname"}, []string{"NAME"}, [][]any{}))
		})
	}
}
