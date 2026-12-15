package types_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"sync/atomic"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

func pgTypeUnitSource(t *testing.T, e *core.Engine) (*catalog.Relation, ids.ObjectRef) {
	t.Helper()
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1247}
	d, ok := e.Catalog.State.Relation(address)
	if !ok {
		t.Fatal("missing type source")
	}
	return d, e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), address)
}
func pgTypeUnitBag(t *testing.T, source *exec.Source, d *catalog.Relation) map[uint32][]sqltype.Value {
	t.Helper()
	bag := make(map[uint32][]sqltype.Value)
	for _, row := range source.Anonymous {
		if len(row) != 32 {
			t.Fatal("row width", len(row))
		}
		for i, v := range row {
			if v.Type() != d.Columns[i].Usage.Type || i < 29 && v.IsNull() {
				t.Fatal("cell type/null", i, v)
			}
		}
		id, err := row[0].OID()
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := bag[id]; exists {
			t.Fatal("duplicate type", id)
		}
		bag[id] = row
	}
	for _, id := range []uint32{16, 20, 22, 23, 25, 30, 1006, 1013, 19, 1003, 71, 210, 13254, 13253, 142, 143, 3614, 3615, 3643, 3645, 600, 603, 1017, 1020, 1790, 2201, 2970, 2949, 5038, 5039} {
		if bag[id] == nil {
			t.Fatal("missing genuine type", id)
		}
	}
	for _, id := range []uint32{4533, 4534, 4535, 6152, 6153, 6155} {
		if bag[id] != nil {
			t.Fatal("unsupported advertised type", id)
		}
	}
	for _, pair := range [][2]uint32{{22, 1006}, {30, 1013}, {142, 143}, {3614, 3643}, {3615, 3645}, {600, 1017}, {603, 1020}, {1790, 2201}, {2970, 2949}, {5038, 5039}} {
		array, err := bag[pair[0]][14].OID()
		if err != nil || array != pair[1] {
			t.Fatal("scalar companion identity", pair, array, err)
		}
		element, err := bag[pair[1]][13].OID()
		if err != nil || element != pair[0] {
			t.Fatal("companion element identity", pair, element, err)
		}
	}
	int4 := bag[23]
	if n, _ := int4[4].Integer(); n != 4 {
		t.Fatal("int4 length", n)
	}
	if b, _ := int4[5].Boolean(); !b {
		t.Fatal("int4 byval")
	}
	if n, _ := int4[14].OID(); n != 1007 {
		t.Fatal("int4 array", n)
	}
	if n, _ := int4[15].ProcedureOID(); n != 42 {
		t.Fatal("int4 input", n)
	}
	if n, _ := int4[16].ProcedureOID(); n != 43 {
		t.Fatal("int4 output", n)
	}
	for _, i := range []int{29, 30, 31} {
		if !int4[i].IsNull() {
			t.Fatal("int4 default/acl is not NULL", i)
		}
	}
	if n, _ := bag[71][11].OID(); n != 1247 {
		t.Fatal("row relation", n)
	}
	if n, _ := bag[210][11].OID(); n != 0 {
		t.Fatal("array relation", n)
	}
	seed := bag[13254]
	tree, err := seed[29].Tree()
	if err != nil {
		t.Fatal(err)
	}
	text, err := tree.StructuralOutput(context.Background())
	if err != nil || text != "{SQLVALUEFUNCTION :op 4 :type 1184 :typmod 2 :location -1}" {
		t.Fatal(text, err)
	}
	size, err := seed[29].NodeTreePayloadSize(t.Context())
	if err != nil || size != 58 {
		t.Fatalf("builtin typdefaultbin payload size = %d, %v; want 58", size, err)
	}
	if seed[30].IsNull() {
		t.Fatal("seeded default is NULL")
	}
	return bag
}
func TestPGTypeCaptureOwnership(t *testing.T) {
	e := engine.New()
	catalogView := e.CatalogRead()
	d, ref := pgTypeUnitSource(t, e)
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, catalogView)
	if len(d.Columns) != 32 || d.RowType != 71 || !d.History.HasIndexes {
		t.Fatal("source definition", d)
	}
	for i, c := range d.Columns {
		if !c.Usage.Valid() {
			t.Fatal("invalid registered type column usage", i, c)
		}
		if c.OriginTable != 1247 || c.OriginAttribute != int16(i+1) || !c.NullabilityKnown || c.Nullable != (i >= 29) {
			t.Fatal("column definition", i, c)
		}
		collation := uint32(0)
		if i == 1 || i == 29 || i == 30 {
			collation = 950
		}
		dimensions := int16(0)
		if i == 31 {
			dimensions = 1
		}
		if c.Usage.Collation.ID != collation || c.DeclaredDimensions != dimensions {
			t.Fatal("attribute usage", i, c)
		}
	}
	descriptors, names := maps.Collect(e.Catalog.State.Descriptors()), maps.Collect(e.Catalog.State.Names())
	capture := func() *exec.Source {
		t.Helper()
		s, err := catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first, second := capture(), capture()
	bag := pgTypeUnitBag(t, second, d)
	if first.Ref != ref || !maps.Equal(descriptors, maps.Collect(e.Catalog.State.Descriptors())) || !maps.Equal(names, maps.Collect(e.Catalog.State.Names())) {
		t.Fatal("capture mutated authority")
	}
	first.Anonymous[0][0] = sqltype.Null(d.Columns[0].Usage.Type)
	first.Anonymous[0] = nil
	if !reflect.DeepEqual(pgTypeUnitBag(t, second, d), bag) {
		t.Fatal("shared capture backing")
	}
	ordinary := func(s *exec.Source, err error) {
		t.Helper()
		if s != nil || err == nil {
			t.Fatal("invalid capture accepted", s, err)
		}
		var state interface{ SQLState() string }
		if errors.As(err, &state) {
			t.Fatal("invariant gained SQLSTATE", err)
		}
	}
	other := engine.New()
	foreign := other.CatalogRead()
	s, err := catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: foreign, Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: other.RoleStore.PublishedRead(&other.Catalog.Owner, foreign), Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: ref, Source: nil, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalog.Read{}, Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: ids.ObjectRef{}, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	badRef := ref
	badRef.Epoch++
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: badRef, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	badRef = ref
	badRef = other.Catalog.Domain.Ref(badRef.Epoch, badRef.Address)
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: badRef, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	badRef = ref
	badRef.Address.ObjectID = 1259
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: badRef, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	for _, badWidth := range []bool{false, true} {
		root := catalog.CloneState(catalogView.State())
		bad := *d
		bad.Columns = append([]catalog.Column(nil), d.Columns...)
		if badWidth {
			bad.Columns = bad.Columns[:31]
		} else {
			bad.Columns[0].Usage.Type, _ = foreign.LookupType(sqltype.Oid)
		}
		root.SetDescriptor(d.Address(), &bad)
		view := e.Catalog.Read(root)
		s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: view, Roles: roles, Ref: ref, Source: &bad, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
		ordinary(s, err)
	}
	// A genuine explicit empty ACL is distinct from an absent/default ACL.
	root := catalog.CloneState(catalogView.State())
	original := catalogView.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 23})
	changed := *original
	changed.ACL = authorization.ACLValue{Explicit: true}
	changed.ACLSyntheticDefault = false
	root.SetDescriptor(changed.Address(), &changed)
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: e.Catalog.Read(root), Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, row := range s.Anonymous {
		if id, _ := row[0].OID(); id == 23 {
			found = true
			if row[31].IsNull() || row[31].ArrayLen() != 0 {
				t.Fatal("explicit empty ACL lost", row[31])
			}
		}
	}
	if !found {
		t.Fatal("modified ACL type absent")
	}
	for _, at := range []int32{1, 10, 100, int32(catalogView.DescriptorCount() + 25)} {
		during, cancel := context.WithCancel(context.Background())
		ctx := &cancelAtErrCheck{Context: during, cancel: cancel, at: at}
		got, err := catalogrt.CaptureRows(pgcatalog.Input{Context: ctx, Catalog: catalogView, Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
		cancel()
		if got != nil || !errors.Is(err, context.Canceled) {
			t.Fatal("canceled partial capture", got, err)
		}
	}
	if err := engine.Reset(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	fresh, freshRef := pgTypeUnitSource(t, e)
	freshCatalog := e.CatalogRead()
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: freshCatalog, Roles: e.RoleStore.PublishedRead(&e.Catalog.Owner, freshCatalog), Ref: freshRef, Source: fresh, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	if err != nil {
		t.Fatal(err)
	}
	// Value pointers must be reowned; compare fixed inventory and relationships,
	// not equality of native descriptor pointers across catalog replacement.
	pgTypeUnitBag(t, s, fresh)
	pgTypeUnitBag(t, second, d)
	if fresh == d || fresh.Columns[0].Usage.Type == d.Columns[0].Usage.Type {
		t.Fatal("replacement did not reown source")
	}
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: freshCatalog, Roles: e.RoleStore.PublishedRead(&e.Catalog.Owner, freshCatalog), Ref: freshRef, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	ordinary(s, err)
	s, err = catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	if err != nil {
		t.Fatal("retained root rejected", err)
	}
	pgTypeUnitBag(t, s, d)
}

func TestPGTypeInstalledDomainAuthority(t *testing.T) {
	e := engine.New()
	install := func() {
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		for _, q := range []string{
			"CREATE EXTENSION intarray",
			"CREATE DOMAIN pt18_query_domain AS query_int",
			"CREATE DOMAIN pt18_query_nested AS pt18_query_domain",
		} {
			enginetest.RoleExecute(t, e, op, q)
		}
	}
	install()
	catalogView := e.CatalogRead()
	source, ref := pgTypeUnitSource(t, e)
	roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, catalogView)
	captured, err := catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: ref, Source: source, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	if err != nil {
		t.Fatal(err)
	}
	oldRows := pgTypeUnitBag(t, captured, source)
	array := func(t *testing.T, view catalog.Read, d *catalog.Type) *catalog.Type {
		t.Helper()
		a, ok := view.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(d.Array)})
		if !ok || a.SQLType.Element() != d.SQLType {
			t.Fatal("missing canonical domain array", d)
		}
		return a
	}
	check := func(view catalog.Read, rows map[uint32][]sqltype.Value) {
		t.Helper()
		base := domainUnitType(t, view, "query_int")
		domain := domainUnitType(t, view, "pt18_query_domain")
		nested := domainUnitType(t, view, "pt18_query_nested")
		ext, ok := view.Extension(base.Extension)
		if !ok || len(ext.Members) != extension.IntarrayMemberCount+extension.IntarrayCompanionCount ||
			len(ext.Installation.Members) != extension.IntarrayMemberCount || catalog.ExtensionMembership(array(t, view, base)) != ext.Address() {
			t.Fatal("missing actual intarray installation")
		}
		if err := extension.StockIntarray.ValidateExtension(view, ext); err != nil {
			t.Fatal(err)
		}
		output := uint32(ext.Installation.Members[2].ObjectID)
		for _, pair := range []struct{ d, base *catalog.Type }{{domain, base}, {nested, domain}} {
			if pair.d.SQLType.DomainBase().Type != pair.base.SQLType {
				t.Fatal("wrong immediate base generation")
			}
			want := sqltype.PGTypeMetadata{
				PostgreSQLAttributeFacts: sqltype.PostgreSQLAttributeFacts{Length: -1, Alignment: "i", Storage: "p"},
				Kind:                     "d", Category: "U", Base: pair.base.SQLType.ID(),
				Input: 2597, Output: output, Receive: 2598, Modifier: -1,
			}
			got, err := pgcatalog.TypeFacts(context.Background(), view, pair.d, sqltype.OutputEnvironment{})
			if err != nil || got != want {
				t.Fatal("installed immediate-domain facts", got, want, err)
			}
			a := array(t, view, pair.d)
			wantArray := sqltype.PGTypeMetadata{
				PostgreSQLAttributeFacts: sqltype.PostgreSQLAttributeFacts{Length: -1, Alignment: "i", Storage: "x"},
				Kind:                     "b", Category: "A", Element: pair.d.SQLType.ID(), Subscript: 6179,
				Input: 750, Output: 751, Receive: 2400, Send: 2401, Analyze: 3816, Modifier: -1,
			}
			gotArray, err := pgcatalog.TypeFacts(context.Background(), view, a, sqltype.OutputEnvironment{})
			if err != nil || gotArray != wantArray {
				t.Fatal("installed domain companion facts", gotArray, wantArray, err)
			}
			row, companion := rows[uint32(pair.d.SQLType.ID())], rows[uint32(a.SQLType.ID())]
			if len(row) != 32 || len(companion) != 32 {
				t.Fatal("missing captured installed domain pair")
			}
			if value, err := row[16].ProcedureOID(); err != nil || value != output {
				t.Fatal("captured inherited output", value, output, err)
			}
			if value, err := row[25].OID(); err != nil || value != uint32(pair.base.SQLType.ID()) {
				t.Fatal("captured immediate base", value, pair.base.SQLType.ID(), err)
			}
			if value, err := companion[13].OID(); err != nil || value != uint32(pair.d.SQLType.ID()) {
				t.Fatal("captured canonical element", value, pair.d.SQLType.ID(), err)
			}
		}
	}
	check(catalogView, oldRows)
	nested := domainUnitType(t, catalogView, "pt18_query_nested")
	for _, name := range []string{"query_int", "pt18_query_domain"} {
		for _, missing := range []bool{true, false} {
			kind := "foreign_generation"
			if missing {
				kind = "missing"
			}
			t.Run(name+"/"+kind, func(t *testing.T) {
				root := catalog.CloneState(catalogView.State())
				original := domainUnitType(t, catalogView, name)
				if missing {
					root.RemoveDescriptor(original.Address())
				} else {
					// Same ID and family, deliberately a different immutable
					// descriptor generation: numeric equality is not authority.
					foreign := *original.SQLType
					replacement := *original
					replacement.SQLType = &foreign
					root.SetDescriptor(original.Address(), &replacement)
				}
				bad := e.Catalog.Read(root)
				for _, d := range []*catalog.Type{nested, array(t, catalogView, nested)} {
					facts, err := pgcatalog.TypeFacts(context.Background(), bad, d, sqltype.OutputEnvironment{})
					if err == nil || facts != (sqltype.PGTypeMetadata{}) {
						t.Fatal("accepted missing/foreign immediate base", facts, err)
					}
					var state interface{ SQLState() string }
					if errors.As(err, &state) {
						t.Fatal("base invariant gained SQLSTATE", err)
					}
				}
			})
		}
	}
	oldBase := domainUnitType(t, catalogView, "query_int")
	if err := engine.Reset(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	install()
	fresh := e.CatalogRead()
	freshSource, freshRef := pgTypeUnitSource(t, e)
	newCapture, err := catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: fresh, Roles: e.RoleStore.PublishedRead(&e.Catalog.Owner, fresh), Ref: freshRef, Source: freshSource, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	if err != nil {
		t.Fatal(err)
	}
	check(fresh, pgTypeUnitBag(t, newCapture, freshSource))
	if domainUnitType(t, fresh, "query_int").SQLType == oldBase.SQLType {
		t.Fatal("reinstallation retained old type generation")
	}
	// Old rows and old catalog-aware inheritance retain their original actual
	// installation even if the receiving catalog reuses numeric addresses.
	check(catalogView, oldRows)
	oldCapture, err := catalogrt.CaptureRows(pgcatalog.Input{Context: t.Context(), Catalog: catalogView, Roles: roles, Ref: ref, Source: source, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGType)
	if err != nil {
		t.Fatal("retained installed catalog rejected", err)
	}
	check(catalogView, pgTypeUnitBag(t, oldCapture, source))
}

// Unit tests name producers by their former engine identifiers. Each one is
// resolved through the real pgcatalog registry, so a missing registration
// fails at package initialization instead of silently testing another path.
var (
	captureAvailableExtensions = registeredCatalogProducer(12081)
	captureDataTypePrivileges  = registeredCatalogProducer(16201)
	captureExtensionCatalog    = registeredCatalogProducer(1255)
	capturePGAM                = registeredCatalogProducer(2601)
	capturePGAggregate         = registeredCatalogProducer(2600)
	capturePGAttribute         = registeredCatalogProducer(1249)
	capturePGCast              = registeredCatalogProducer(2605)
	capturePGCollation         = registeredCatalogProducer(3456)
	capturePGConstraint        = registeredCatalogProducer(2606)
	capturePGCursors           = registeredCatalogProducer(12077)
	capturePGDatabase          = registeredCatalogProducer(1262)
	capturePGDefaultACL        = registeredCatalogProducer(826)
	capturePGDepend            = registeredCatalogProducer(2608)
	capturePGDescription       = registeredCatalogProducer(2609)
	capturePGEnum              = registeredCatalogProducer(3501)
	capturePGGroup             = registeredCatalogProducer(12008)
	capturePGIndexes           = registeredCatalogProducer(12002)
	capturePGNamespace         = registeredCatalogProducer(2615)
	capturePGOpclass           = registeredCatalogProducer(2616)
	capturePGOperator          = registeredCatalogProducer(2617)
	capturePGParameterACL      = registeredCatalogProducer(6243)
	capturePGRange             = registeredCatalogProducer(3541)
	capturePGRoles             = registeredCatalogProducer(12007)
	capturePGSequence          = registeredCatalogProducer(2224)
	capturePGSettings          = registeredCatalogProducer(16202)
	capturePGShDescription     = registeredCatalogProducer(2396)
	capturePGTablespace        = registeredCatalogProducer(1213)
	capturePGType              = registeredCatalogProducer(1247)
	capturePGUser              = registeredCatalogProducer(12014)
	capturePreparedSource      = registeredCatalogProducer(12001)
	captureTablePrivileges     = registeredCatalogProducer(16200)
	captureTableViewSummary    = registeredCatalogProducer(12000)
	captureTimezoneSource      = registeredCatalogProducer(12004)
)

// cancelAtErrCheck drives existing cooperative cancellation boundaries without
// sleeps or production hooks. Its embedded real context owns Done and Err state.
type cancelAtErrCheck struct {
	context.Context
	cancel context.CancelFunc
	at     int32
	checks atomic.Int32
}

func (c *cancelAtErrCheck) Err() error {
	if c.checks.Add(1) == c.at {
		c.cancel()
	}
	return c.Context.Err()
}

func registeredCatalogProducer(oid ids.OID) pgcatalog.Producer {
	produce, ok := pgcatalog.ProducerFor(oid)
	if !ok {
		panic(fmt.Sprintf("no catalog producer registered for OID %d", oid))
	}
	return produce
}
