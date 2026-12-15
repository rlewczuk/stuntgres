package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

// REL_18_6: the two scalar snapshot types and their canonical companions are
// real pg_type identities whose in/out/recv/send routines stay lookup-only
// regproc targets. Scalar columns keep value codecs independent of companion
// array admission.
func TestReferencePGTypeSnapshot(t *testing.T) {
	pgTypeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(steps ...fixture.Step) {
			t.Helper()
			for _, s := range steps {
				fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
			}
		}
		run(
			fixture.Exec("CREATE TABLE snap18_source(a txid_snapshot, b pg_snapshot)", 0),
			fixture.Exec("INSERT INTO snap18_source VALUES ('10:20:10,15','1:4:2,3')", 1),
			fixture.Exec("CREATE MATERIALIZED VIEW snap18_mv AS SELECT a,b FROM snap18_source", 1),
		)
		const projection = "SELECT oid,typname,typlen,typbyval,typalign,typstorage,typcategory,typcollation,typinput::regproc AS input,typoutput::regproc AS output,typreceive::regproc AS receive,typsend::regproc AS send,typarray,typelem FROM pg_type WHERE oid IN (2949,2970,5038,5039) ORDER BY oid"
		rows := [][]any{
			{int64(2949), "_txid_snapshot", int64(-1), false, "d", "x", "A", int64(0), "array_in", "array_out", "array_recv", "array_send", int64(0), int64(2970)},
			{int64(2970), "txid_snapshot", int64(-1), false, "d", "x", "U", int64(0), "txid_snapshot_in", "txid_snapshot_out", "txid_snapshot_recv", "txid_snapshot_send", int64(2949), int64(0)},
			{int64(5038), "pg_snapshot", int64(-1), false, "d", "x", "U", int64(0), "pg_snapshot_in", "pg_snapshot_out", "pg_snapshot_recv", "pg_snapshot_send", int64(5039), int64(0)},
			{int64(5039), "_pg_snapshot", int64(-1), false, "d", "x", "A", int64(0), "array_in", "array_out", "array_recv", "array_send", int64(0), int64(5038)},
		}
		s := fixture.Select(projection, []string{"oid", "typname", "typlen", "typbyval", "typalign", "typstorage", "typcategory", "typcollation", "input", "output", "receive", "send", "typarray", "typelem"}, []string{"OID", "NAME", "INT2", "BOOL", "CHAR", "CHAR", "CHAR", "OID", "REGPROC", "REGPROC", "REGPROC", "REGPROC", "OID", "OID"}, rows)
		fixture.PgDescriptionRows(t, p, b, s)
		fixture.PgDescriptionRows(t, p, b, fixture.Prepared(s))
		run(fixture.Select("SELECT format_type(2970,NULL::integer) AS scalar,format_type(5038,NULL::integer) AS snapshot,format_type(2949,NULL::integer) AS scalar_array,format_type(5039,NULL::integer) AS snapshot_array", []string{"scalar", "snapshot", "scalar_array", "snapshot_array"}, []string{"TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{{"txid_snapshot", "pg_snapshot", "txid_snapshot[]", "pg_snapshot[]"}}))
		run(fixture.Select("SELECT a::text AS scalar,b::text AS snapshot FROM snap18_source", []string{"scalar", "snapshot"}, []string{"TEXT", "TEXT"}, [][]any{{"10:20:10,15", "1:4:2,3"}}))
		// bob's materialized-view column discovery: the pg_type join must keep
		// both snapshot attributes instead of dropping them.
		join := "SELECT a.attnum,a.attname,CASE WHEN udttype.typelem<>0 AND udttype.typlen=-1 THEN 'ARRAY'::text ELSE format_type(a.atttypid,a.atttypmod) END AS data_type,udttype.typname,n.nspname FROM pg_attribute a JOIN pg_class c ON c.oid=a.attrelid JOIN pg_namespace n ON n.oid=c.relnamespace JOIN pg_type udttype ON udttype.oid=a.atttypid WHERE c.relkind='m' AND c.relname='snap18_mv' AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum"
		fixture.PgDescriptionRows(t, p, b, fixture.Select(join, []string{"attnum", "attname", "data_type", "typname", "nspname"}, []string{"INT2", "NAME", "TEXT", "NAME", "NAME"}, [][]any{
			{int64(1), "a", "txid_snapshot", "txid_snapshot", "public"},
			{int64(2), "b", "pg_snapshot", "pg_snapshot", "public"},
		}))
	})
}
