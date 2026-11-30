package reference_test

import (
	"database/sql"
	"encoding/hex"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePageinspectGISTCatalogIdentity(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		q := "SELECT o.oid::bigint>0 AS opaque_valid,r.oid::bigint>0 AS raw_valid,t.oid::bigint>0 AS typed_valid,o.oid<>r.oid AS or_distinct,o.oid<>t.oid AS ot_distinct,r.oid<>t.oid AS rt_distinct,o.proowner=r.proowner AS same_or,o.proowner=t.proowner AS same_ot FROM pg_proc o JOIN pg_namespace n ON n.oid=o.pronamespace JOIN pg_proc r ON r.pronamespace=n.oid JOIN pg_proc t ON t.pronamespace=n.oid WHERE n.nspname='gist_part' AND o.proname='gist_page_opaque_info' AND r.proname='gist_page_items_bytea' AND t.proname='gist_page_items' AND o.proargtypes::text='17' AND r.proargtypes::text='17' AND t.proargtypes::text='17 2205'"
		gistBoth(t, p, b, c, fixture.Select(q, []string{"opaque_valid", "raw_valid", "typed_valid", "or_distinct", "ot_distinct", "rt_distinct", "same_or", "same_ot"}, []string{"BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true, true, true, true, true, true}}))
		for i, name := range gistMembers {
			s := gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i))
			s.Args = nil
			s.Query = "SELECT * FROM gist_part." + name + "('\\x" + hex.EncodeToString(gistImage(1, gistPointTuple())) + "'::bytea"
			if i == 2 {
				s.Query += ",'gist_idx'"
			}
			s.Query += ")"
			if i > 0 {
				s.Query += " ORDER BY itemoffset"
			}
			gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
		}
	})
}
