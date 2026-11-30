package reference_test

import (
	"database/sql"
	"reflect"
	"stuntgres/reference/fixture"
	"testing"
)

// Reused by the public feature smoke before identity/control transitions. This
// exercises actual decoding, not merely provider installation or Ping.
func gistSmokeSemantics(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	for i := range gistMembers {
		q := gistQuery(i)
		st, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		for _, s := range []fixture.Step{gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i)), gistStep(i, nil, gistNullRows(i)), gistStep(i, make([]byte, 8192), gistNullRows(i)), gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i))} {
			s = gistMetadata(s, b.PG, false)
			gistBoth(t, p, b, c, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{"CREATE TABLE gist_smoke_include(p point,t text,i integer)", "CREATE INDEX gist_smoke_include_idx ON gist_smoke_include USING gist(p) INCLUDE(t,i)"} {
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
	}
	// Independent upstream INCLUDE witness: p stored as a degenerate box; t is
	// text '1', and i is NULL. Null bitmap bits p,t set; data begins at16.
	var box []byte
	for range 4 {
		box = append(box, brinLE64(0x3ff0000000000000)...)
	}
	gistTyped(t, p, b, c, gistImage(1, gistTuple(append(box, brinShort([]byte("1"))...), []byte{3, 0, 0, 0})), "gist_smoke_include_idx", `(p) INCLUDE (t, i)=("(1,1),(1,1)") INCLUDE (1, null)`)
	gistTyped(t, p, b, c, gistImage(0, gistTuple(box, nil)), "gist_smoke_include_idx", `(p)=("(1,1),(1,1)")`)
	var notices []fixture.Diagnostic
	_, nc, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
	for _, i := range []int{1, 2} {
		for _, prepared := range []bool{false, true} {
			notices = nil
			s := gistStep(i, gistImage(3, gistPointTuple()), nil)
			if prepared {
				s = fixture.Prepared(s)
			}
			fixture.RunStep(t, p.Ctx, nc, rec, s)
			want := []fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: "page is deleted"}}
			if !reflect.DeepEqual(notices, want) {
				t.Fatal("deleted GiST smoke notices", notices, want)
			}
		}
	}
	notices = nil
	fixture.RunStep(t, p.Ctx, nc, rec, gistStep(0, gistImage(3), [][]any{{"12345678/9ABCDEF0", "1020304/5060708", int64(4294967295), "{leaf,deleted}"}}))
	if len(notices) != 0 {
		t.Fatal("opaque inspection emitted deletion notice", notices)
	}
}
