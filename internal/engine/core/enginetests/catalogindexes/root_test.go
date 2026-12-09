package catalogindexes_test

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// compareCatalogKeyValue is a test-local per-type comparator independent of
// index.Ordering. NULL sorts last (default btree semantics).
func compareCatalogKeyValue(t testing.TB, a, b sqltype.Value) int {
	t.Helper()
	if a.IsNull() || b.IsNull() {
		if a.IsNull() == b.IsNull() {
			return 0
		}
		if a.IsNull() {
			return 1
		}
		return -1
	}
	if a.Type().ID() != b.Type().ID() {
		t.Fatalf("key type mismatch: %v vs %v", a.Type().ID(), b.Type().ID())
	}
	switch a.Type().ID() {
	case sqltype.Oid:
		av, err := a.OID()
		if err != nil {
			t.Fatal(err)
		}
		bv, err := b.OID()
		if err != nil {
			t.Fatal(err)
		}
		return cmp.Compare(av, bv)
	case sqltype.Regproc:
		av, err := a.ProcedureOID()
		if err != nil {
			t.Fatal(err)
		}
		bv, err := b.ProcedureOID()
		if err != nil {
			t.Fatal(err)
		}
		return cmp.Compare(av, bv)
	case sqltype.Int2, sqltype.Int4, sqltype.Int8:
		av, err := a.Integer()
		if err != nil {
			t.Fatal(err)
		}
		bv, err := b.Integer()
		if err != nil {
			t.Fatal(err)
		}
		return cmp.Compare(av, bv)
	case sqltype.Bool:
		av, err := a.Boolean()
		if err != nil {
			t.Fatal(err)
		}
		bv, err := b.Boolean()
		if err != nil {
			t.Fatal(err)
		}
		if av == bv {
			return 0
		}
		if !av {
			return -1
		}
		return 1
	case sqltype.Float4, sqltype.Float8:
		av, err := a.Float()
		if err != nil {
			t.Fatal(err)
		}
		bv, err := b.Float()
		if err != nil {
			t.Fatal(err)
		}
		aNaN, bNaN := math.IsNaN(av), math.IsNaN(bv)
		if aNaN || bNaN {
			if aNaN == bNaN {
				return 0
			}
			if aNaN {
				return 1
			}
			return -1
		}
		return cmp.Compare(av, bv)
	case sqltype.Name, sqltype.Text, sqltype.Char:
		av, err := a.Text()
		if err != nil {
			t.Fatal(err)
		}
		bv, err := b.Text()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Compare(av, bv)
	case sqltype.OidVector:
		al, bl := a.ArrayLen(), b.ArrayLen()
		if c := cmp.Compare(al, bl); c != 0 {
			return c
		}
		for i := range al {
			ae, err := a.ArrayElement(i).OID()
			if err != nil {
				t.Fatal(err)
			}
			be, err := b.ArrayElement(i).OID()
			if err != nil {
				t.Fatal(err)
			}
			if c := cmp.Compare(ae, be); c != 0 {
				return c
			}
		}
		return 0
	default:
		t.Fatalf("unexpected catalog key type %v", a.Type().ID())
		return 0
	}
}

func compareCatalogKeyTuple(t testing.TB, a, b []sqltype.Value) int {
	t.Helper()
	if len(a) != len(b) {
		t.Fatalf("key width mismatch: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if c := compareCatalogKeyValue(t, a[i], b[i]); c != 0 {
			return c
		}
	}
	return 0
}

func querySQLValues(t testing.TB, e *core.Engine, sql string) [][]sqltype.Value {
	t.Helper()
	r := enginetest.Run(t, e, sql)
	width := len(r.Rows.Schema())
	var out [][]sqltype.Value
	for {
		row := make([]sqltype.Value, width)
		ok, err := r.Rows.Next(context.Background(), row)
		if err != nil {
			t.Fatal(sql, err)
		}
		if !ok {
			break
		}
		out = append(out, row)
	}
	return out
}

// assertRootMatchesAuthority independently projects and sorts cell.Rows using
// compareCatalogKeyValue, verifies Generation, Positions permutation, exact
// entry ordering/values, and compares the sorted key multiset against SQL rows.
func assertRootMatchesAuthority(
	t testing.TB,
	e *core.Engine,
	cell *index.CatalogCell,
	def pgcatalog.CatalogIndexDefinition,
	root *index.CatalogRoot,
) {
	t.Helper()
	if root == nil || root.Index == nil || root.Index.Address().ObjectID != def.IndexOID {
		t.Fatalf("%s: unexpected root descriptor %v", def.Name, root)
	}
	if root.Generation != cell.Generation {
		t.Fatalf("%s: root generation %d != cell generation %d", def.Name, root.Generation, cell.Generation)
	}
	if len(root.Entries) != len(cell.Rows) {
		t.Fatalf("%s: len(Entries)=%d != len(Rows)=%d", def.Name, len(root.Entries), len(cell.Rows))
	}
	slots := make([]int, def.KeyCount())
	cols := make([]string, def.KeyCount())
	for k := range def.KeyCount() {
		attr, _ := def.Key(k)
		slot := cell.Source.IndexForAttribute(attr)
		if slot < 0 {
			t.Fatalf("%s: missing key attribute %d", def.Name, attr)
		}
		slots[k] = slot
		cols[k] = `"` + cell.Source.Columns[slot].Name + `"`
	}
	type expectedEntry struct {
		keys []sqltype.Value
		pos  int
	}
	want := make([]expectedEntry, len(cell.Rows))
	for i, row := range cell.Rows {
		keys := make([]sqltype.Value, len(slots))
		for k, slot := range slots {
			keys[k] = row[slot]
		}
		want[i] = expectedEntry{keys: keys, pos: i}
	}
	slices.SortStableFunc(want, func(a, b expectedEntry) int {
		if c := compareCatalogKeyTuple(t, a.keys, b.keys); c != 0 {
			return c
		}
		return cmp.Compare(a.pos, b.pos)
	})
	seen := make([]bool, len(cell.Rows))
	for i, entry := range root.Entries {
		if entry.Position < 0 || entry.Position >= len(cell.Rows) || seen[entry.Position] {
			t.Fatalf("%s: entry %d invalid/duplicate position %d", def.Name, i, entry.Position)
		}
		seen[entry.Position] = true
		if entry.Position != want[i].pos {
			t.Fatalf("%s: entry %d position=%d want %d", def.Name, i, entry.Position, want[i].pos)
		}
		if compareCatalogKeyTuple(t, entry.Keys, want[i].keys) != 0 {
			t.Fatalf("%s: entry %d keys mismatch", def.Name, i)
		}
	}
	sqlRows := querySQLValues(t, e, `SELECT `+strings.Join(cols, ", ")+` FROM pg_catalog."`+cell.Source.Name()+`"`)
	slices.SortStableFunc(sqlRows, func(a, b []sqltype.Value) int {
		return compareCatalogKeyTuple(t, a, b)
	})
	if len(sqlRows) != len(root.Entries) {
		t.Fatalf("%s: SQL row count %d != root entry count %d", def.Name, len(sqlRows), len(root.Entries))
	}
	for i := range sqlRows {
		if compareCatalogKeyTuple(t, root.Entries[i].Keys, sqlRows[i]) != 0 {
			t.Fatalf("%s: SQL key mismatch at sorted position %d", def.Name, i)
		}
	}
}

func populateRootFixture(t testing.TB, e *core.Engine) {
	t.Helper()
	for _, stmt := range []string{
		"CREATE FUNCTION sir_fn(int) RETURNS int LANGUAGE sql AS 'SELECT $1'",
		"CREATE FUNCTION sir_fn(text) RETURNS text LANGUAGE sql AS 'SELECT $1'",
		"CREATE TABLE sir_dep_parent(id int PRIMARY KEY, v text DEFAULT 'x')",
		"CREATE TABLE sir_dep_child(id int PRIMARY KEY, pid int REFERENCES sir_dep_parent(id), w int)",
		"CREATE INDEX sir_dep_child_w ON sir_dep_child(w)",
		"CREATE VIEW sir_dep_view AS SELECT p.id, c.w FROM sir_dep_parent p JOIN sir_dep_child c ON c.pid = p.id",
		"CREATE TYPE sir_comp AS (a int, b text)",
		"CREATE TYPE sir_enum AS ENUM ('alpha', 'gamma')",
		"ALTER TYPE sir_enum ADD VALUE 'beta' BEFORE 'gamma'",
		"CREATE ROLE sir_group",
		"CREATE ROLE sir_member",
		"GRANT sir_group TO sir_member",
		"SELECT lo_from_bytea(42424, '\\x0102'::bytea)",
		"INSERT INTO sir_dep_parent VALUES (1, 'one'), (2, 'two')",
		"INSERT INTO sir_dep_child VALUES (10, 1, 100), (20, 2, 200)",
		"CREATE STATISTICS sir_stat ON id, w FROM sir_dep_child",
		"ANALYZE sir_dep_child",
	} {
		enginetest.Run(t, e, stmt)
	}
}

func TestCatalogIndexRootContents(t *testing.T) {
	e := engine.New()
	populateRootFixture(t, e)
	ctx := context.Background()

	parentSet := make(map[ids.OID]bool)
	var parentOIDs []ids.OID
	for d := range pgcatalog.CatalogIndexDefinitions() {
		if !parentSet[d.ParentOID] {
			parentSet[d.ParentOID] = true
			parentOIDs = append(parentOIDs, d.ParentOID)
		}
	}
	slices.Sort(parentOIDs)

	checked := 0
	sawDuplicateNonunique := false
	sawZeroContypid := false
	sawProcOverloads := 0
	sawEnumSortOrders := false
	for _, parentOID := range parentOIDs {
		rb, err := e.PrepareCatalogIndexRebuild(ctx, parentOID)
		if err != nil {
			t.Fatalf("PrepareCatalogIndexRebuild(%d): %v", parentOID, err)
		}
		if err := rb.Validate(ctx); err != nil {
			t.Fatalf("Validate(%d): %v", parentOID, err)
		}
		cell := rb.Cell()
		for _, def := range pgcatalog.CatalogIndexesOf(parentOID) {
			root, err := cell.Root(ctx, def.IndexOID)
			if err != nil {
				t.Fatalf("Root(%s): %v", def.Name, err)
			}
			assertRootMatchesAuthority(t, e, cell, def, root)
			checked++

			switch def.IndexOID {
			case 2673: // pg_depend_depender_index (nonunique composite)
				for i := 1; i < len(root.Entries); i++ {
					if compareCatalogKeyTuple(t, root.Entries[i-1].Keys, root.Entries[i].Keys) == 0 {
						sawDuplicateNonunique = true
						break
					}
				}
			case 2666: // pg_constraint_contypid_index (zero oid keys)
				for _, entry := range root.Entries {
					if oid, err := entry.Keys[0].OID(); err == nil && oid == 0 {
						sawZeroContypid = true
						break
					}
				}
			case 2691: // pg_proc_proname_args_nsp_index (oidvector_ops)
				for _, entry := range root.Entries {
					if name, err := entry.Keys[0].Text(); err == nil && name == "sir_fn" {
						sawProcOverloads++
					}
				}
			case 3534: // pg_enum_typid_sortorder_index (float4_ops)
				var labels []string
				var orders []float64
				for _, entry := range root.Entries {
					label, err := cell.Rows[entry.Position][3].Text()
					if err == nil && (label == "alpha" || label == "beta" || label == "gamma") {
						f, err := entry.Keys[1].Float()
						if err != nil {
							t.Fatal(err)
						}
						labels = append(labels, label)
						orders = append(orders, f)
					}
				}
				if slices.Equal(labels, []string{"alpha", "beta", "gamma"}) && orders[0] < orders[1] && orders[1] < orders[2] {
					sawEnumSortOrders = true
				}
			case 3597, 3593: // pg_seclabel_object_index, pg_shseclabel_object_index (genuinely empty)
				if len(root.Entries) != 0 {
					t.Fatalf("%s: expected 0 entries, got %d", def.Name, len(root.Entries))
				}
			}
		}
		rb.Discard()
	}
	if checked != 123 {
		t.Fatalf("checked %d definitions, want 123", checked)
	}
	if !sawDuplicateNonunique || !sawZeroContypid || sawProcOverloads != 2 || !sawEnumSortOrders {
		t.Fatalf("missing key witnesses: dup=%v zero=%v proc=%d enum=%v", sawDuplicateNonunique, sawZeroContypid, sawProcOverloads, sawEnumSortOrders)
	}
}

func TestCatalogIndexRootProbe(t *testing.T) {
	e := engine.New()
	populateRootFixture(t, e)
	ctx := context.Background()

	// Prefix and full probes on pg_depend (nonunique composite).
	depRB, err := e.PrepareCatalogIndexRebuild(ctx, 2608)
	if err != nil {
		t.Fatal(err)
	}
	defer depRB.Discard()
	depCell := depRB.Cell()
	if len(depCell.Rows) == 0 {
		t.Fatal("pg_depend should be populated")
	}
	sampleRow := depCell.Rows[0]
	positions, ok, err := depCell.Probe(ctx, []int{0, 1}, []sqltype.Value{sampleRow[0], sampleRow[1]})
	if err != nil || !ok || len(positions) == 0 {
		t.Fatalf("pg_depend prefix probe: ok=%v len=%d err=%v", ok, len(positions), err)
	}
	if !slices.IsSorted(positions) {
		t.Fatalf("pg_depend prefix probe positions not ascending: %v", positions)
	}
	for _, pos := range positions {
		if compareCatalogKeyTuple(t, depCell.Rows[pos][:2], sampleRow[:2]) != 0 {
			t.Fatalf("pg_depend prefix mismatch at row %d", pos)
		}
	}
	fullPos, ok, err := depCell.Probe(ctx, []int{0, 1, 2}, []sqltype.Value{sampleRow[0], sampleRow[1], sampleRow[2]})
	if err != nil || !ok || len(fullPos) == 0 {
		t.Fatalf("pg_depend full probe: ok=%v len=%d err=%v", ok, len(fullPos), err)
	}

	// NULL probe returns empty match.
	nullOID := sqltype.Null(sampleRow[0].Type())
	nullPos, ok, err := depCell.Probe(ctx, []int{0}, []sqltype.Value{nullOID})
	if err != nil || !ok || len(nullPos) != 0 {
		t.Fatalf("NULL probe: ok=%v len=%d err=%v", ok, len(nullPos), err)
	}
	depRoot, err := depCell.Root(ctx, 2673)
	if err != nil {
		t.Fatal(err)
	}
	nullLookup, err := depRoot.Lookup(ctx, []sqltype.Value{nullOID})
	if err != nil || len(nullLookup) != 0 {
		t.Fatalf("NULL Lookup: len=%d err=%v", len(nullLookup), err)
	}

	// D8 non-leading OID fallback on pg_type.typrelid.
	typeRB, err := e.PrepareCatalogIndexRebuild(ctx, pgcatalog.TypeOID)
	if err != nil {
		t.Fatal(err)
	}
	defer typeRB.Discard()
	typeCell := typeRB.Cell()
	typrelidSlot := -1
	typtypeSlot := -1
	for i, col := range typeCell.Source.Columns {
		if col.Name == "typrelid" {
			typrelidSlot = i
		}
		if col.Name == "typtype" {
			typtypeSlot = i
		}
	}
	if typrelidSlot < 0 || typtypeSlot < 0 {
		t.Fatalf("missing pg_type slots: typrelid=%d typtype=%d", typrelidSlot, typtypeSlot)
	}
	compRows := querySQLValues(t, e, "SELECT oid FROM pg_class WHERE relname='sir_comp'")
	if len(compRows) != 1 {
		t.Fatalf("expected 1 pg_class row for sir_comp, got %d", len(compRows))
	}
	compRelOID := compRows[0][0]
	d8Pos, ok, err := typeCell.Probe(ctx, []int{typrelidSlot}, []sqltype.Value{compRelOID})
	if err != nil || !ok || len(d8Pos) != 1 {
		t.Fatalf("D8 typrelid probe: ok=%v pos=%v err=%v", ok, d8Pos, err)
	}
	if name, err := typeCell.Rows[d8Pos[0]][1].Text(); err != nil || name != "sir_comp" {
		t.Fatalf("D8 typrelid row name=%q err=%v", name, err)
	}
	// Non-leading non-OID column returns ok=false.
	kindVal := sqltype.String(typeCell.Source.Columns[typtypeSlot].Usage.Type, "c")
	if pos, ok, err := typeCell.Probe(ctx, []int{typtypeSlot}, []sqltype.Value{kindVal}); err != nil || ok || pos != nil {
		t.Fatalf("uncovered column probe: ok=%v pos=%v err=%v", ok, pos, err)
	}

	// Duplicate unique key -> 23505 with documented message and detail.
	view := e.CatalogRead()
	nsSource, _ := view.Relation(relationAddress(2615))
	nsNameIdx, _ := view.Relation(relationAddress(2684))
	nsOIDIdx, _ := view.Relation(relationAddress(2685))
	nsRB, err := e.PrepareCatalogIndexRebuild(ctx, 2615)
	if err != nil {
		t.Fatal(err)
	}
	defer nsRB.Discard()
	dupRows := slices.Clone(nsRB.Cell().Rows)
	var publicRow []sqltype.Value
	for _, row := range dupRows {
		if name, err := row[1].Text(); err == nil && name == "public" {
			publicRow = slices.Clone(row)
			break
		}
	}
	if publicRow == nil {
		t.Fatal("missing public namespace row")
	}
	fakeOID, err := sqltype.OIDValue(nsSource.Columns[0].Usage.Type, 99999)
	if err != nil {
		t.Fatal(err)
	}
	publicRow[0] = fakeOID
	dupRows = append(dupRows, publicRow)
	dupCell := index.NewCatalogCell(view, nsSource, []*catalog.Relation{nsNameIdx, nsOIDIdx}, dupRows, true)
	_, err = dupCell.Root(ctx, 2684)
	var diag *sqlstate.Error
	if !errors.As(err, &diag) ||
		diag.Code != "23505" ||
		diag.Message != `could not create unique index "pg_namespace_nspname_index"` ||
		diag.Detail != "Key (nspname)=(public) is duplicated." ||
		diag.Schema != "pg_catalog" ||
		diag.Table != "pg_namespace" ||
		diag.Constraint != "pg_namespace_nspname_index" {
		t.Fatalf("duplicate unique key diagnostic = %#v (err=%v)", diag, err)
	}

	// Context cancellation on BuildCatalogRoot, Root, Lookup and Probe.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := index.BuildCatalogRoot(canceled, view, nsSource, nsOIDIdx, nsRB.Cell().Rows, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("BuildCatalogRoot canceled err = %v", err)
	}
	coldCell := index.NewCatalogCell(view, nsSource, []*catalog.Relation{nsNameIdx, nsOIDIdx}, nsRB.Cell().Rows, true)
	if _, err := coldCell.Root(canceled, 2685); !errors.Is(err, context.Canceled) {
		t.Fatalf("Root canceled err = %v", err)
	}
	if _, _, err := coldCell.Probe(canceled, []int{0}, []sqltype.Value{fakeOID}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Probe canceled err = %v", err)
	}
	nsRoot, err := coldCell.Root(ctx, 2685)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nsRoot.Lookup(canceled, []sqltype.Value{fakeOID}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Lookup canceled err = %v", err)
	}
}
