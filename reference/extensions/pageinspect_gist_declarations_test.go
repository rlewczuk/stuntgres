package reference_test

import (
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func gistCheckColumns(t *testing.T, columns []*sql.ColumnType, names, types []string, pg, view bool) {
	t.Helper()
	if len(columns) != len(names) {
		t.Fatal("GiST metadata width", len(columns), names)
	}
	for i, c := range columns {
		if c.Name() != names[i] || c.DatabaseTypeName() != types[i] {
			t.Fatal("GiST declaration", i, c.Name(), c.DatabaseTypeName(), names[i], types[i])
		}
		var scan reflect.Type
		switch types[i] {
		case "INT8":
			scan = reflect.TypeFor[int64]()
		case "INT2":
			scan = reflect.TypeFor[int64]()
			if pg {
				scan = reflect.TypeFor[int16]()
			}
		case "BOOL":
			scan = reflect.TypeFor[bool]()
		case "TEXT":
			scan = reflect.TypeFor[string]()
		case "BYTEA":
			scan = reflect.TypeFor[[]byte]()
		case "TID", "PG_LSN", "_TEXT", "RECORD":
			scan = reflect.TypeFor[string]()
			if pg {
				scan = reflect.TypeFor[any]()
			}
		default:
			t.Fatal("missing GiST scan expectation", types[i])
		}
		if c.ScanType() != scan {
			t.Fatal("GiST scan type", i, c.ScanType(), scan)
		}
		nullable, known := c.Nullable()
		want := view && !pg
		if nullable != want || known != want {
			t.Fatal("GiST nullability", i, nullable, known, want)
		}
		length, known := c.Length()
		wantLength, wantKnown := int64(0), false
		if types[i] == "TEXT" || pg && types[i] == "BYTEA" {
			wantLength, wantKnown = 1<<63-1, true
		}
		if length != wantLength || known != wantKnown {
			t.Fatal("GiST length", i, length, known, "want", wantLength, wantKnown)
		}
		precision, scale, known := c.DecimalSize()
		if precision != 0 || scale != 0 || known {
			t.Fatal("GiST precision", i, precision, scale, known)
		}
	}
}
func gistMetadata(s fixture.Step, pg, view bool) fixture.Step {
	s.CheckMetadata = func(t *testing.T, r *sql.Rows) {
		cols, err := r.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		gistCheckColumns(t, cols, s.Columns, s.Types, pg, view)
	}
	return s
}
func gistDeclaration(i int, name, schema, owner string) fixture.Step {
	args := "17"
	allargs := []string{"{17,3220,3220,20,1009}", "{17,21,27,21,16,17}", "{17,2205,21,27,21,16,25}"}[i]
	modes := "{i"
	names := "{page,"
	nargs := int64(1)
	rows := float64(0)
	if i == 2 {
		args = "17 2205"
		modes += ",i"
		names = "{page,index_oid,"
		nargs = 2
	}
	if i > 0 {
		rows = 1000
	}
	modes += strings.Repeat(",o", len(gistNames[i])) + "}"
	names += strings.Join(gistNames[i], ",") + "}"
	parallel := "s"
	if i == 2 {
		parallel = "r"
	}
	q := "SELECT p.proname::text AS name,n.nspname::text AS schema,r.rolname::text AS owner,p.pronargs::integer AS nargs,p.prorettype::bigint AS result,p.proargtypes::text AS args,p.proallargtypes::text AS allargs,p.proargmodes::text AS modes,p.proargnames::text AS names,p.proretset AS sets,p.prorows AS rows,p.proisstrict AS strict,p.provolatile::text AS volatility,p.proparallel::text AS parallel,p.prosrc AS source,l.lanname::text AS language FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace JOIN pg_roles r ON r.oid=p.proowner JOIN pg_language l ON l.oid=p.prolang JOIN pg_depend d ON d.objid=p.oid JOIN pg_extension e ON e.oid=d.refobjid WHERE d.classid=1255 AND d.refclassid=3079 AND d.deptype='e' AND e.extname='pageinspect' AND p.proname='" + name + "' AND n.nspname='" + schema + "' AND p.proargtypes::text='" + args + "'"
	return fixture.Select(q, []string{"name", "schema", "owner", "nargs", "result", "args", "allargs", "modes", "names", "sets", "rows", "strict", "volatility", "parallel", "source", "language"}, []string{"TEXT", "TEXT", "TEXT", "INT4", "INT8", "TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "FLOAT4", "BOOL", "TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{{name, schema, owner, nargs, int64(2249), args, allargs, modes, names, i > 0, rows, true, "v", parallel, gistMembers[i], "c"}})
}
func gistMissing(query, signature string, args ...any) fixture.Step {
	return fixture.ImplicitError(query, fixture.Diagnostic{Code: "42883", Message: "function " + signature + " does not exist", Hint: "No function matches the given name and argument types. You might need to add explicit type casts.", Position: fixture.Position(15)}, args...)
}
func TestReferencePageinspectGISTDeclarations(t *testing.T) {
	t.Run("missing_installation", func(t *testing.T) {
		gistCaseSetup(t, false, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for i := range gistMembers {
				s := gistStep(i, gistImage(1, gistPointTuple()), nil)
				sig := "gist_part." + gistMembers[i] + "(unknown)"
				if i == 2 {
					sig = "gist_part." + gistMembers[i] + "(unknown, regclass)"
				}
				gistBoth(t, p, b, c, gistMissing(s.Query, sig, s.Args...))
			}
		})
	})
	t.Run("installed", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			owner := "postgres"
			if b.PG {
				owner = "stuntgres"
			}
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE DOMAIN gist_part.image AS bytea", 0))
			gistBoth(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM gist_data", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
			for i, name := range gistMembers {
				gistBoth(t, p, b, c, gistDeclaration(i, name, "gist_part", owner))
				for _, s := range []fixture.Step{gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i)), gistStep(i, nil, gistNullRows(i)), gistStep(i, make([]byte, 8192), gistNullRows(i))} {
					gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
				}
				empty := gistStep(i, gistImage(1), nil)
				empty.Query = strings.Split(empty.Query, " ORDER BY")[0] + " WHERE false"
				gistBoth(t, p, b, c, gistMetadata(empty, b.PG, false))
				s := gistStep(i, gistImage(1, gistPointTuple()), gistRows(t, i))
				arg := "page => $1::bytea::gist_part.image"
				if i == 2 {
					arg = "index_oid => $2::regclass, page => $1::bytea::gist_part.image"
				}
				s.Query = "SELECT * FROM gist_part." + name + "(" + arg + ")"
				if i > 0 {
					s.Query += " ORDER BY itemoffset"
				}
				gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
				bad := "SELECT * FROM gist_part." + name + "(1)"
				gistBoth(t, p, b, c, gistMissing(bad, "gist_part."+name+"(integer)"))
			}
			for _, page := range [][]byte{nil, make([]byte, 8192)} {
				gistBoth(t, p, b, c, fixture.Select("SELECT gist_part.gist_page_opaque_info($1)", []string{"gist_page_opaque_info"}, []string{"RECORD"}, [][]any{{nil}}, page))
			}
			gistBoth(t, p, b, c, fixture.Select("SELECT (gist_part.gist_page_opaque_info($1)).*", gistNames[0], gistTypes[0], gistRows(t, 0), gistImage(1)))
		})
	})
}
