package pgcatalog_test

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func pgExtensionUnitSource(t *testing.T, e *core.Engine) (*catalog.Relation, ids.ObjectRef) {
	t.Helper()
	a := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 3079}
	d, ok := e.Catalog.State.Relation(a)
	if !ok {
		t.Fatal("missing pg_extension")
	}
	return d, e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), a)
}

func pgExtensionUnitShape(t *testing.T, e *core.Engine) *catalog.Relation {
	t.Helper()
	d, _ := pgExtensionUnitSource(t, e)
	owner := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres")
	if d.Name() != "pg_extension" || d.Namespace().ObjectID != 11 || d.RelationKind != catalog.CatalogRelation || d.ColumnMeta.HighWater != 8 || len(d.Columns) != 8 || d.Owner != owner || owner.ID() != 10 {
		t.Fatal("relation identity", d, owner)
	}
	names := [8]string{"oid", "extname", "extowner", "extnamespace", "extrelocatable", "extversion", "extconfig", "extcondition"}
	typeIDs := [8]sqltype.ID{26, 19, 26, 26, 16, 25, 1028, 1009}
	collations := [8]uint32{0, 950, 0, 0, 0, 950, 0, 950}
	for i, c := range d.Columns {
		owned, ok := e.CatalogRead().LookupType(typeIDs[i])
		if !ok || c.Name != names[i] || c.Usage.Type != owned || c.Usage.Type.ID() != typeIDs[i] || c.Usage.Typmod != -1 || uint32(c.Usage.Collation.ID) != collations[i] || c.Nullable != (i >= 6) || !c.NullabilityKnown || c.OriginTable != 3079 || c.OriginAttribute != int16(i+1) || d.Attributes[i] != int32(i+1) || d.Index[names[i]] != i {
			t.Fatal("column", i, c)
		}
	}
	if err := (core.RelationProvider).Validate(e.CatalogRead(), d); err != nil {
		t.Fatal(err)
	}
	if len(d.Security.ACL.Entries) != 1 || !d.Security.ACL.Explicit || !d.Security.ACL.Entries[0].Grantee.Public || d.Security.ACL.Entries[0].Grantor != owner || d.Security.ACL.Entries[0].Privileges != authorization.SelectPrivilege {
		t.Fatal("PUBLIC SELECT", d.Security.ACL)
	}
	if d.RowType != 10074 {
		t.Fatal("existing native rowtype", d.RowType)
	}
	row := e.Catalog.State.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10074})
	array := e.Catalog.State.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10073})
	ownedRow, ok := e.CatalogRead().LookupType(10074)
	ownedArray, arrayOK := e.CatalogRead().LookupArray(ownedRow)
	if !ok || !arrayOK || ownedRow != row.SQLType || ownedArray != array.SQLType || row.Array != 10073 || array.SQLType.Element() != row.SQLType || row.OwningRelation != d.Address() || array.OwningRelation != d.Address() || row.Owner != owner || array.Owner != owner {
		t.Fatal("row/array ownership", row, array)
	}
	return d
}

func pgExtensionUnitCapturedRow(t *testing.T, rows [][]sqltype.Value, ext *catalog.Extension, wantRelocatable bool) []sqltype.Value {
	t.Helper()
	var found []sqltype.Value
	for _, row := range rows {
		name, err := row[1].Text()
		if err != nil {
			t.Fatal("extension name", err)
		}
		if name != ext.Name() {
			continue
		}
		if found != nil {
			t.Fatal("duplicate extension row", name)
		}
		found = row
	}
	if found == nil {
		t.Fatal("missing extension row", ext.Name())
	}
	for i, expected := range []ids.OID{ext.Address().ObjectID, ids.OID(ext.Owner.ID()), ext.TargetNamespace.ObjectID} {
		actual, err := found[[]int{0, 2, 3}[i]].OID()
		if err != nil || actual != uint32(expected) {
			t.Fatal("descriptor-derived identity", i, actual, expected, err)
		}
	}
	version, versionErr := found[5].Text()
	relocatable, relocatableErr := found[4].Boolean()
	if versionErr != nil || relocatableErr != nil || version != ext.Version || relocatable != wantRelocatable || !found[6].IsNull() || !found[7].IsNull() {
		t.Fatal("extension descriptor attributes", found, versionErr, relocatableErr)
	}
	return found
}

func TestPGExtensionShapeAndOwnership(t *testing.T) {
	e := engine.New()
	d := pgExtensionUnitShape(t, e)
	foreign, _ := engine.New().CatalogRead().LookupType(sqltype.Oid)
	invalid := *d
	invalid.Columns = append([]catalog.Column(nil), d.Columns...)
	invalid.Columns[0].Usage.Type = foreign
	if err := (core.RelationProvider).Validate(e.CatalogRead(), &invalid); err == nil {
		t.Fatal("foreign generation accepted")
	}
	class := e.Catalog.State.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1259})
	rows, err := captureCatalogSourceLocked(e, context.Background(), e.CatalogRead(), e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()), e.Catalog.Domain.Ref(e.CatalogRead().Epoch(), class.Address()), class)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, row := range rows.Anonymous {
		oid, _ := row[0].OID()
		if oid != 3079 {
			continue
		}
		name, _ := row[1].Text()
		ns, _ := row[2].OID()
		kind, _ := row[class.Index["relkind"]].Text()
		count, _ := row[class.Index["relnatts"]].Integer()
		if name != "pg_extension" || ns != 11 || kind != "r" || count != 8 {
			t.Fatal("pg_class projection", row)
		}
		found++
	}
	if found != 1 {
		t.Fatal("pg_class identity count", found)
	}
}

func TestPGExtensionCapture(t *testing.T) {
	e := engine.New()
	d, ref := pgExtensionUnitSource(t, e)
	before, names := maps.Collect(e.Catalog.State.Descriptors()), maps.Collect(e.Catalog.State.Names())
	old, err := captureCatalogSourceLocked(e, context.Background(), e.CatalogRead(), e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()), ref, d)
	if err != nil || old == nil {
		t.Fatal("capture", old, err)
	}
	if old.Ref != ref || old.Anonymous == nil || old.Count() != 1 || !maps.Equal(before, maps.Collect(e.Catalog.State.Descriptors())) || !maps.Equal(names, maps.Collect(e.Catalog.State.Names())) {
		t.Fatal("bootstrap immutable capture", old)
	}
	bootstrap := e.Catalog.State.MustExtension(e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "plpgsql"}))
	pgExtensionUnitCapturedRow(t, old.Anonymous, bootstrap, false)
	root := &plan.ProjectNode{QuerySchema: plan.QuerySchema(d.Columns), Child: &plan.SourceNode{QuerySchema: plan.QuerySchema(d.Columns), Ref: ref}}
	for i, c := range d.Columns {
		root.Expressions = append(root.Expressions, plan.ColumnExpr{Info: expr.Info{Usage: c.Usage}, Origin: ref, Scope: 1, Frame: 1, Slot: i})
	}
	executable, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: d, CatalogOwner: (e.CatalogRead()).CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureExtensionCatalog)
	if err != nil {
		t.Fatal(err)
	}
	rows, count, err := exec.Finalize(context.Background(), root, executable, nil)
	if err != nil {
		t.Fatal("bootstrap captured source must execute", err)
	}
	if count != 1 || !reflect.DeepEqual(rows.Schema(), d.Columns) {
		t.Fatal("bootstrap result shape/count", rows.Schema(), count)
	}
	var destination [8]sqltype.Value
	if next, err := rows.Next(context.Background(), destination[:]); !next || err != nil || !reflect.DeepEqual(destination[:], old.Anonymous[0]) {
		t.Fatal("bootstrap result row", next, err)
	}
	if next, err := rows.Next(context.Background(), destination[:]); next || err != nil {
		t.Fatal("bootstrap result EOF", next, err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	for _, width := range []int{0, 7, 9} {
		invalid := *d
		invalid.Columns = make([]catalog.Column, width)
		if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: &invalid, CatalogOwner: (e.CatalogRead()).CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureExtensionCatalog); err == nil || rows != nil {
			t.Fatal("malformed width", width, rows, err)
		}
	}
	foreign := engine.New()
	for i, c := range d.Columns {
		invalid := *d
		invalid.Columns = append([]catalog.Column(nil), d.Columns...)
		invalid.Columns[i].Usage.Type, _ = foreign.CatalogRead().LookupType(c.Usage.Type.ID())
		if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: &invalid, CatalogOwner: (e.CatalogRead()).CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureExtensionCatalog); err == nil || rows != nil {
			t.Fatal("foreign column", i, rows, err)
		}
	}
	state := *e.Catalog.State
	for a := range state.Descriptors() {
		if a.ClassID == ids.RelationClassID {
			state.RemoveDescriptor(a)
		}
	}
	view := e.Catalog.Read(&state)
	if rows, err := captureCatalogSourceLocked(e, context.Background(), view, e.RoleStore.PublishedRead(&e.Catalog.Owner, view), ref, d); err != nil || rows == nil || rows.Count() != 1 || !reflect.DeepEqual(rows.Anonymous, old.Anonymous) {
		t.Fatal("unrelated inventory dependency", rows, err)
	}
	state.RemoveDescriptor(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 1028})
	if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: view, Ref: ref, Source: d, CatalogOwner: (view).CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureExtensionCatalog); err == nil || rows != nil {
		t.Fatal("missing array descriptor", rows, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: ctx, Catalog: e.CatalogRead(), Ref: ref, Source: d, CatalogOwner: (e.CatalogRead()).CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureExtensionCatalog); rows != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled capture", rows, err)
	}
	retained := &exec.Stage{Source: old, Columns: d.Columns}
	original := append([]catalog.Column(nil), retained.Schema()...)
	for _, replace := range []func() error{
		func() error { return engine.Reset(context.Background(), e) },
		func() error { _, err := replaceWithFreshCatalog(context.Background(), e); return err },
	} {
		if err := replace(); err != nil {
			t.Fatal(err)
		}
		fresh := pgExtensionUnitShape(t, e)
		for i, c := range fresh.Columns {
			if c.Usage.Type == d.Columns[i].Usage.Type {
				t.Fatal("generation not reminted", i)
			}
		}
		if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: d, CatalogOwner: (e.CatalogRead()).CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureExtensionCatalog); err == nil || rows != nil {
			t.Fatal("old source accepted in replacement", rows, err)
		}
		if !reflect.DeepEqual(retained.Schema(), original) || old.Ref != ref || old.Count() != 1 {
			t.Fatal("retained source/schema changed")
		}
	}
	if next, err := retained.Next(context.Background(), destination[:]); !next || err != nil || !reflect.DeepEqual(destination[:], old.Anonymous[0]) {
		t.Fatal("retained bootstrap row changed", next, err)
	}
	if next, err := retained.Next(context.Background(), destination[:]); next || err != nil {
		t.Fatal("retained bootstrap EOF", next, err)
	}
	if err := retained.Close(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(retained.Schema(), original) {
		t.Fatal("schema lost after EOF/Close")
	}
}

func TestPGExtensionCaptureInstalled(t *testing.T) {
	e := engine.New()
	d, ref := pgExtensionUnitSource(t, e)
	bootstrapRows, err := captureCatalogSourceLocked(e, context.Background(), e.CatalogRead(), e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()), ref, d)
	if err != nil || bootstrapRows == nil || bootstrapRows.Count() != 1 {
		t.Fatal("fresh installed catalog", bootstrapRows, err)
	}
	bootstrap := e.Catalog.State.MustExtension(e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "plpgsql"}))
	pgExtensionUnitCapturedRow(t, bootstrapRows.Anonymous, bootstrap, false)
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION unaccent")
	address := e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "unaccent"})
	ext := e.Catalog.State.MustExtension(address)
	d = pgExtensionUnitShape(t, e)
	captured, err := captureCatalogSourceLocked(e, context.Background(), e.CatalogRead(), e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()), ref, d)
	if err != nil || captured == nil || captured.Count() != 2 {
		t.Fatal("installed descriptor not projected", captured, err)
	}
	pgExtensionUnitCapturedRow(t, captured.Anonymous, ext, true)
	pgExtensionUnitCapturedRow(t, captured.Anonymous, bootstrap, false)
	if bootstrapRows.Count() != 1 || captured.Ref != ref || !reflect.DeepEqual(bootstrapRows.Anonymous[0], pgExtensionUnitCapturedRow(t, captured.Anonymous, bootstrap, false)) {
		t.Fatal("capture resampled or lost bound identity", bootstrapRows, captured)
	}
}

// replaceWithFreshCatalog replaces e's catalog with a new engine's.
func replaceWithFreshCatalog(ctx context.Context, e *core.Engine) (core.ChangeSet, error) {
	fresh := engine.New()
	return e.ReplaceCatalog(ctx, fresh, fresh.CatalogRead())
}
