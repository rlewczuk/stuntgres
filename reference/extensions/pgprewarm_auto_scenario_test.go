package reference_test

import (
	"database/sql"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	pwAutoDump = "SELECT pw_part.autoprewarm_dump_now() AS dumped"
	pwAutoStart = "SELECT pw_part.autoprewarm_start_worker() AS started"
	pwAutoInstall = "CREATE EXTENSION pg_prewarm SCHEMA pw_part VERSION '1.2'"
	pwAutoDumpName = "autoprewarm_dump_now"
	pwAutoStartName = "autoprewarm_start_worker"
)

func pwAutoMissing(query, signature string) fixture.Step {
	s := pwError(query, "42883", "function "+signature+" does not exist")
	s.Diagnostic.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
	s.Diagnostic.Position = fixture.Position(strings.Index(query, signature[:strings.IndexByte(signature, '(')]) + 1)
	return s
}

func pwAutoDenied(query, name string) fixture.Step {
	s := pwError(query, "42501", "permission denied for function "+name)
	s.ErrorStage = "execute"
	return s
}

func pwAutoHeld(t *testing.T, p *fixture.Pair, c *sql.Conn, query string) fixture.HeldStatement {
	t.Helper()
	st, err := c.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatal(query, err)
	}
	return fixture.HeldStatement{Executor: c, Statement: st, SQL: query}
}

func pwAutoComputed(s fixture.Step, pg bool) fixture.Step {
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		cols, err := rows.ColumnTypes()
		if err != nil || len(cols) != len(s.Types) {
			t.Fatal("computed descriptor", cols, err)
		}
		for i, col := range cols {
			var scan reflect.Type
			switch s.Types[i] {
			case "VOID":
				scan = reflect.TypeFor[string]()
				if pg {
					scan = reflect.TypeFor[any]()
				}
			case "INT8":
				scan = reflect.TypeFor[int64]()
			default:
				t.Fatal("unexpected computed type", s.Types[i])
			}
			if col.Name() != s.Columns[i] || col.DatabaseTypeName() != s.Types[i] || col.ScanType() != scan {
				t.Fatalf("column %d = %s/%s/%v, want %s/%s/%v", i, col.Name(), col.DatabaseTypeName(), col.ScanType(), s.Columns[i], s.Types[i], scan)
			}
			if nullable, known := col.Nullable(); nullable || known {
				t.Fatal("computed nullability", col.Name(), nullable, known)
			}
			if length, known := col.Length(); length != 0 || known {
				t.Fatal("computed length", col.Name(), length, known)
			}
			if precision, scale, known := col.DecimalSize(); precision != 0 || scale != 0 || known {
				t.Fatal("computed precision", col.Name(), precision, scale, known)
			}
		}
	}
	return s
}

func pwAutoStarted(query string, pg bool) fixture.Step {
	return pwAutoComputed(fixture.Select(query, []string{"started"}, []string{"VOID"}, [][]any{{""}}), pg)
}

func pwAutoCount(query string, n int64) fixture.Step {
	return fsMetadata(fixture.Select(query, []string{"dumped"}, []string{"INT8"}, [][]any{{n}}), false)
}

func pwAutoFile(t *testing.T, p *fixture.Pair) map[fixture.AutoprewarmBlock]struct{} {
	t.Helper()
	blocks, err := fixture.ReadAutoprewarmDump(p.Ctx)
	if err != nil {
		t.Fatal("read published PostgreSQL autoprewarm.blocks", err)
	}
	image := make(map[fixture.AutoprewarmBlock]struct{}, len(blocks))
	for _, block := range blocks {
		if _, exists := image[block]; exists {
			t.Fatal("duplicate shared-buffer coordinate in autoprewarm.blocks", block)
		}
		image[block] = struct{}{}
	}
	return image
}

func pwAutoBlock(t *testing.T, p *fixture.Pair, c *sql.Conn, table string, block int64) fixture.AutoprewarmBlock {
	t.Helper()
	node, space, database := bcStorage(t, p, c, table)
	return fixture.AutoprewarmBlock{Database: database, Tablespace: space, FileNode: node, Fork: 0, Block: block}
}

// Only the native logical total is fixed. With no periodic writer, each PG
// cursor is checked against the file from that invocation, not a second census.
func pwAutoCapture(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, x fixture.Executor, query string, native int64, prepared, view bool, present, absent []fixture.AutoprewarmBlock) map[fixture.AutoprewarmBlock]struct{} {
	t.Helper()
	s := pwAutoCount(query, native)
	s.Prepared = prepared
	if view {
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) { bcMetadata(t, rows, b.PG, true, s.Columns, s.Types) }
	}
	var image map[fixture.AutoprewarmBlock]struct{}
	if b.PG {
		capacity := bcCapacity(t, p, c)
		s.CheckScan = func(t *testing.T, _ *sql.Rows, row int) {
			if row != 0 {
				t.Fatal("dump exposed more than one row")
			}
			image = pwAutoFile(t, p)
			if int64(len(image)) == 0 || int64(len(image)) > capacity {
				t.Fatal("dump outside physical shared_buffers bounds", len(image), capacity)
			}
			for _, block := range present {
				if _, ok := image[block]; !ok {
					t.Fatal("dump omitted resident block", block, "from image of", len(image), "blocks")
				}
			}
			for _, block := range absent {
				if _, ok := image[block]; ok {
					t.Fatal("dump contained a nonresident or local block", block)
				}
			}
			s.Rows[0][0] = int64(len(image))
		}
	}
	fixture.RunStep(t, p.Ctx, x, b.Recorder, s)
	return image
}

func pwAutoCaptures(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, query string, native int64, view bool, present, absent []fixture.AutoprewarmBlock) {
	t.Helper()
	pwAutoCapture(t, p, b, c, c, query, native, false, view, present, absent)
	pwAutoCapture(t, p, b, c, c, query, native, true, view, present, absent)
	held := pwAutoHeld(t, p, c, query)
	defer held.Statement.Close()
	pwAutoCapture(t, p, b, c, held, query, native, false, view, present, absent)
}
