package reference_test

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

var gistMoved = []string{"opaque_info", "raw_items", "typed_items"}
var gistViews = []string{"gist_opaque_view", "gist_raw_view", "gist_typed_view"}

func gistView(i int, rows [][]any) fixture.Step {
	q := "SELECT * FROM " + gistViews[i]
	if i > 0 {
		q += " ORDER BY itemoffset"
	}
	return fixture.Select(q, gistNames[i], gistTypes[i], rows)
}
func gistStoredCheck(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held []fixture.HeldStatement, moved bool) {
	t.Helper()
	for i := range gistMembers {
		s := gistMetadata(gistView(i, gistRows(t, i)), b.PG, true)
		gistBoth(t, p, b, c, s)
		if held != nil {
			fixture.RunStep(t, p.Ctx, held[i], b.Recorder, s)
		}
		name, schema := gistMembers[i], "gist_part"
		if moved {
			name, schema = gistMoved[i], "gist_moved"
		}
		direct := gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i))
		args := "page => $1"
		if i == 2 {
			args = "index_oid => $2::regclass, page => $1"
		}
		direct.Query = "SELECT * FROM " + schema + "." + name + "(" + args + ")"
		if i > 0 {
			direct.Query += " ORDER BY itemoffset"
		}
		gistBoth(t, p, b, c, gistMetadata(direct, b.PG, false))
	}
	gistBoth(t, p, b, c, fixture.Select("SELECT raw FROM gist_images", []string{"raw"}, []string{"BYTEA"}, [][]any{{string(gistImage(1, gistPointTuple()))}}))
	gistBoth(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM gist_data", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
}
func gistStoredTransitions(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held []fixture.HeldStatement) {
	t.Helper()
	for _, raw := range [][]byte{nil, make([]byte, 8192), gistImage(1), gistImage(1, gistPointTuple())} {
		var input any
		if raw != nil {
			input = raw
		}
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("UPDATE gist_images SET raw=$1", 1, input))
		for i := range gistMembers {
			rows := gistNullRows(i)
			if len(raw) > 0 && raw[14] != 0 {
				if i == 0 {
					rows = gistRows(t, 0)
				} else {
					rows = nil
					if raw[12] == 28 {
						rows = gistRows(t, i)
					}
				}
			}
			s := gistMetadata(gistView(i, rows), b.PG, true)
			gistBoth(t, p, b, c, s)
			if held != nil {
				fixture.RunStep(t, p.Ctx, held[i], b.Recorder, s)
			}
		}
	}
}
func gistStoredAuthority(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held []fixture.HeldStatement) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET SESSION AUTHORIZATION gist_reader", 0))
	for i := range gistMembers {
		s := fixture.ImplicitError(held[i].SQL, fixture.Diagnostic{Code: "42501", Message: "must be superuser to use raw page functions"})
		s.SelectRows = true
		s.ErrorStage = "execute"
		fixture.RunStep(t, p.Ctx, held[i], b.Recorder, s)
	}
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("RESET SESSION AUTHORIZATION", 0))
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("UPDATE gist_images SET raw=NULL", 1))
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("SET SESSION AUTHORIZATION gist_reader", 0))
	for i := range gistMembers {
		fixture.RunStep(t, p.Ctx, held[i], b.Recorder, gistMetadata(gistView(i, gistNullRows(i)), b.PG, true))
	}
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("RESET SESSION AUTHORIZATION", 0))
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("UPDATE gist_images SET raw=$1", 1, gistImage(1, gistPointTuple())))
}
func gistRetain(t *testing.T, p *fixture.Pair, c *sql.Conn, reset func()) {
	t.Helper()
	snapshots := make([]*sql.Rows, len(gistMembers))
	for i := range snapshots {
		r, err := c.QueryContext(p.Ctx, gistView(i, nil).Query)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		snapshots[i] = r
	}
	reset()
	for i, r := range snapshots {
		columns, err := r.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		gistCheckColumns(t, columns, gistNames[i], gistTypes[i], false, true)
		var rows [][]any
		for r.Next() {
			row := make([]any, len(gistNames[i]))
			dest := make([]any, len(row))
			for j := range row {
				dest[j] = &row[j]
			}
			if err := r.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			for j := range row {
				row[j] = fixture.Normalize(row[j])
			}
			rows = append(rows, row)
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		if err := r.Close(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(rows, gistRows(t, i)) {
			t.Fatal("retained GiST rows changed", i, rows, gistRows(t, i))
		}
		gistCheckColumns(t, columns, gistNames[i], gistTypes[i], false, true)
	}
}
func gistBadOwner(t *testing.T, dump string) string {
	t.Helper()
	const marker = "-- stuntgres-extension-owners-v3 "
	start, end, payload := fixture.CatalogExtensionOwnerDirective(t, dump, "pageinspect", true)
	var record map[string]json.RawMessage
	if err := json.Unmarshal(payload, &record); err != nil {
		t.Fatal(err)
	}
	var members []map[string]json.RawMessage
	if err := json.Unmarshal(record["members"], &members); err != nil {
		t.Fatal(err)
	}
	match := -1
	for i, member := range members {
		var kind, schema, name, signature, version string
		for key, target := range map[string]*string{"kind": &kind, "schema": &schema, "name": &name, "signature": &signature, "version": &version} {
			if err := json.Unmarshal(member[key], target); err != nil {
				t.Fatal(err)
			}
		}
		if kind == "procedure" && schema == "gist_moved" && name == gistMoved[2] && signature == "pg_catalog.bytea, pg_catalog.regclass" && version == "1.13" && member["declaration"] != nil {
			if match != -1 {
				t.Fatal("duplicate symbolic typed GiST declaration")
			}
			match = i
		}
	}
	if match == -1 {
		t.Fatal("missing symbolic typed GiST declaration")
	}
	members[match]["owner"] = json.RawMessage(`"gist_absent_owner"`)
	var err error
	record["members"], err = json.Marshal(members)
	if err != nil {
		t.Fatal(err)
	}
	payload, err = json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return dump[:start] + marker + base64.StdEncoding.EncodeToString(payload) + dump[end:]
}
func gistControls(t *testing.T, smoke bool) {
	fixture.RoleReferenceCleanup(t, []string{"gist_owner", "gist_reader"})
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		for _, q := range []string{"CREATE ROLE gist_owner SUPERUSER", "CREATE SCHEMA gist_moved", "CREATE TABLE gist_images(raw bytea)"} {
			run(fixture.Exec(q, 0))
		}
		run(fixture.Exec("INSERT INTO gist_images VALUES($1)", 1, gistImage(1, gistPointTuple())))
		for _, q := range []string{"CREATE VIEW gist_opaque_view AS SELECT (gist_part.gist_page_opaque_info(raw)).* FROM gist_images", "CREATE VIEW gist_raw_view AS SELECT f.* FROM gist_images CROSS JOIN LATERAL gist_part.gist_page_items_bytea(raw) AS f", "CREATE VIEW gist_typed_view AS SELECT f.* FROM gist_images CROSS JOIN LATERAL gist_part.gist_page_items(raw,'gist_idx'::regclass) AS f"} {
			run(fixture.Exec(q, 0))
		}
		held := make([]fixture.HeldStatement, 3)
		for i := range held {
			q := gistView(i, nil).Query
			st, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			held[i] = fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		}
		if smoke {
			gistSmokeSemantics(t, p, b, c)
			gistAuthority(t, p, b, c)
			for i := range gistMembers {
				gistBoth(t, p, b, c, gistError(i, []byte{1, 2, 3}, "22023", "invalid page size", "Expected 8192 bytes, got 3."))
			}
		} else {
			run(fixture.Exec("CREATE ROLE gist_reader", 0))
		}
		for _, q := range []string{"GRANT USAGE ON SCHEMA public,gist_part,gist_moved TO gist_reader", "GRANT SELECT ON gist_opaque_view,gist_raw_view,gist_typed_view,gist_images,gist_data TO gist_reader"} {
			run(fixture.Exec(q, 0))
		}
		gistStoredCheck(t, p, b, c, held, false)
		gistStoredTransitions(t, p, b, c, held)
		originalDump := ""
		if !b.PG {
			originalDump = fixture.ExtensionDump(t, p.Ctx, p.Native)
		}
		for i, name := range gistMembers {
			signature := "bytea"
			if i == 2 {
				signature += ",regclass"
			}
			var identity int64
			q := "SELECT p.oid::bigint FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='gist_part' AND p.proname='" + name + "'"
			if err := c.QueryRowContext(p.Ctx, q).Scan(&identity); err != nil || identity <= 0 {
				t.Fatal("installed GiST identity", identity, err)
			}
			for _, q := range []string{"ALTER FUNCTION gist_part." + name + "(" + signature + ") OWNER TO gist_owner", "ALTER FUNCTION gist_part." + name + "(" + signature + ") RENAME TO " + gistMoved[i], "ALTER FUNCTION gist_part." + gistMoved[i] + "(" + signature + ") SET SCHEMA gist_moved"} {
				run(fixture.Exec(q, 0))
			}
			s := gistStep(i, gistImage(1, gistPointTuple()), nil)
			sig := "gist_part." + name + "(unknown)"
			if i == 2 {
				sig = "gist_part." + name + "(unknown, regclass)"
			}
			gistBoth(t, p, b, c, gistMissing(s.Query, sig, s.Args...))
			gistBoth(t, p, b, c, fixture.Select("SELECT p.oid::bigint AS id FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='gist_moved' AND p.proname='"+gistMoved[i]+"'", []string{"id"}, []string{"INT8"}, [][]any{{identity}}))
			gistBoth(t, p, b, c, gistDeclaration(i, gistMoved[i], "gist_moved", "gist_owner"))
		}
		gistStoredCheck(t, p, b, c, held, true)
		gistStoredTransitions(t, p, b, c, held)
		gistStoredAuthority(t, p, b, c, held)
		gistStoredCheck(t, p, b, c, held, true)
		if b.PG {
			return
		}
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
		other, destination, rec := pgcryptoControlDestination(t, p, "gist_restore")
		for _, q := range []string{"CREATE ROLE gist_owner SUPERUSER", "CREATE ROLE gist_reader"} {
			if _, err := other.ExecContext(p.Ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		restored := fixture.Backend{DB: other, Recorder: rec}
		if err := stuntgres.Restore(p.Ctx, other, strings.NewReader(originalDump)); err != nil {
			t.Fatal(err)
		}
		gistStoredCheck(t, p, restored, destination, nil, false)
		if err := stuntgres.Restore(p.Ctx, other, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		gistStoredCheck(t, p, restored, destination, nil, true)
		gistStoredTransitions(t, p, restored, destination, nil)
		if fixture.ExtensionDump(t, p.Ctx, other) != dump {
			t.Fatal("GiST deterministic symbolic redump changed")
		}
		gistRetain(t, p, c, func() {
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
		})
		run(fixture.Select("SELECT extname::text AS name FROM pg_extension WHERE extname='pageinspect'", []string{"name"}, []string{"TEXT"}, nil))
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal(err)
		}
		gistStoredCheck(t, p, b, c, held, true)
		gistStoredAuthority(t, p, b, c, held)
		before := fixture.ExtensionDump(t, p.Ctx, p.Native)
		for _, bad := range []string{"CREATE EXTENSION missing_pageinspect_provider;", gistBadOwner(t, dump)} {
			if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(bad)); err == nil {
				t.Fatal("invalid GiST restore accepted")
			}
			if fixture.ExtensionDump(t, p.Ctx, p.Native) != before {
				t.Fatal("failed GiST restore replaced live state")
			}
			gistStoredCheck(t, p, b, c, held, true)
		}
	})
}
func TestReferencePageinspectGISTControls(t *testing.T)     { gistControls(t, false) }
func TestReferencePageinspectGISTFeatureSmoke(t *testing.T) { gistControls(t, true) }
