package core_test

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"stuntgres/internal/engine/core"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func pgParameterACLUnitFixture(t *testing.T) (*core.Engine, *session.Operation, authorization.PrincipalRef) {
	t.Helper()
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	reader := roleAttributeCreate(t, e, op, "grant_reader", true, parser.RoleOptions{}).Ref
	return e, op, reader
}

func pgParameterACLUnitSource(t *testing.T, e *core.Engine, catalog catalog.Read) (*catalog.Relation, ids.ObjectRef) {
	t.Helper()
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.ParameterClassID}
	d, ok := catalog.Relation(address)
	if !ok {
		t.Fatal("missing pg_parameter_acl")
	}
	return d, e.Catalog.Domain.Ref(catalog.Epoch(), address)
}

func pgParameterACLUnitCapture(t *testing.T, e *core.Engine, catalog catalog.Read, roles authorization.Read) *exec.Source {
	t.Helper()
	d, ref := pgParameterACLUnitSource(t, e, catalog)
	rows, err := captureCatalogSourceLocked(e, context.Background(), catalog, roles, ref, d)
	if err != nil || rows == nil || rows.Ref != ref || rows.Anonymous == nil {
		t.Fatal("capture", rows, err)
	}
	return rows
}

// Expected ACLITEM layouts are independent of the production mask converter.
func pgParameterACLUnitEntries(t *testing.T, e *core.Engine, value sqltype.Value, want map[uint32][3]uint32) {
	t.Helper()
	if value.IsNull() || value.Type().ID() != 1034 || value.ArrayLen() != len(want) {
		t.Fatal("ACL shape", value)
	}
	if len(want) == 0 {
		if value.ArrayRank() != 0 {
			t.Fatal("empty ACL must be zero dimensional")
		}
	} else if value.ArrayRank() != 1 || value.ArrayDimension(0) != (sqltype.ArrayDimension{Lower: 1, Length: int32(len(want))}) {
		t.Fatal("ACL dimensions")
	}
	seen := make(map[uint32]bool)
	for i := range value.ArrayLen() {
		authority, grantee, grantor, privileges, options, err := value.ArrayElement(i).ACLItem()
		expected, exists := want[grantee]
		if err != nil || authority != &e.RoleStore.ACLAuthority || !exists || seen[grantee] || expected != ([3]uint32{grantor, privileges, options}) {
			t.Fatal("ACL provenance/masks", grantee, grantor, privileges, options, err)
		}
		seen[grantee] = true
	}
}

func TestPGParameterACLShapeAndOwnership(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	d, _ := pgParameterACLUnitSource(t, e, view)
	owner := e.RoleStore.Domain.Principal(authorization.BootstrapPrincipalID)
	if d.Name() != "pg_parameter_acl" || d.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 11}) || d.Owner != owner || d.Owner.ID() != 10 || d.RelationKind != catalog.CatalogRelation || d.VirtualView || len(d.Columns) != 3 || d.ColumnMeta.HighWater != 3 || !d.History.HasIndexes {
		t.Fatal("relation identity", d)
	}
	for i, name := range []string{"oid", "parname", "paracl"} {
		id := []sqltype.ID{26, 25, 1034}[i]
		collation := []uint32{0, 950, 0}[i]
		typ, _ := view.LookupType(id)
		c := d.Columns[i]
		if c.Name != name || c.Usage.Type != typ || c.Usage.Typmod != -1 || uint32(c.Usage.Collation.ID) != collation || c.Nullable != (i == 2) || !c.NullabilityKnown || c.OriginTable != 6243 || c.OriginAttribute != int16(i+1) || d.Attributes[i] != int32(i+1) || d.Index[name] != i {
			t.Fatal("column", i, c)
		}
		fact := pgcatalog.AttributeMetadata(d, i)
		dimensions := int16(0)
		if i == 2 {
			dimensions = 1
		}
		if fact.Name != name || fact.TypeID != uint32(id) || fact.Number != int32(i+1) || fact.Typmod != -1 || fact.NotNull != (i < 2) || fact.Dimensions != dimensions || fact.Collation != collation {
			t.Fatal("attribute", i, fact)
		}
	}
	if err := (core.RelationProvider).Validate(view, d); err != nil {
		t.Fatal(err)
	}
	if !d.Security.ACL.Explicit || len(d.Security.ACL.Entries) != 1 || !d.Security.ACL.Entries[0].Grantee.Public || d.Security.ACL.Entries[0].Grantor != owner || d.Security.ACL.Entries[0].Privileges != authorization.SelectPrivilege {
		t.Fatal("PUBLIC SELECT", d.Security.ACL)
	}
	row := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10097})
	array := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 10096})
	ownedArray, ok := view.LookupArray(row.SQLType)
	if !ok || d.RowType != 10097 || row.Array != 10096 || ownedArray != array.SQLType || array.SQLType.Element() != row.SQLType || row.OwningRelation != d.Address() || array.OwningRelation != d.Address() || row.Owner != owner || array.Owner != owner {
		t.Fatal("row/array ownership", row, array)
	}
	if !pgcatalog.SummaryTable(6243) || !pgcatalog.CatalogHasIndexes(6243) || pgcatalog.ClassKind(view, d) != "r" || pgcatalog.ClassPersistence(view, d) != "p" {
		t.Fatal("discovery")
	}
	class := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1259})
	facts, err := pgcatalog.ClassRow(pgcatalog.Input{Context: context.Background(), Catalog: view, Roles: e.Roles(), CatalogOwner: &e.Catalog.Owner, Source: class, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, d)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := facts[15].Boolean()
	if err != nil || !shared {
		t.Fatal("shared", shared, err)
	}
	space, err := facts[8].OID()
	if err != nil || space != 1664 {
		t.Fatal("pg_global", space, err)
	}
	for _, oid := range []ids.OID{6244, 6245, 6246, 6247} {
		if _, exists := view.Find(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}); exists {
			t.Fatal("fabricated backing relation", oid)
		}
	}
	if rows := pgParameterACLUnitCapture(t, e, view, e.Roles()); rows.Count() != 0 {
		t.Fatal("pristine rows")
	}
}

func TestPGParameterACLCapture(t *testing.T) {
	e, op, reader := pgParameterACLUnitFixture(t)
	request := parameterSpaceRequest(parser.ObjectGrantKindParameter, "lc_messages", "PACL_UNIT.Custom")
	if err := applyObjectGrantUnit(e, op, request); err != nil {
		t.Fatal(err)
	}
	public := parameterSpaceRequest(parser.ObjectGrantKindParameter, "lc_messages")
	public.GrantOption = false
	public.Privileges = []parser.GrantPrivilege{{Name: "set"}}
	public.Grantees = []parser.GrantGrantee{{Public: true}}
	if err := applyObjectGrantUnit(e, op, public); err != nil {
		t.Fatal(err)
	}
	view, roles := e.CatalogRead(), e.Roles()
	state, nextOID, revision := e.Catalog.State, e.Catalog.NextOID(), e.Catalog.NextRevision()
	descriptors, names := maps.Collect(state.Descriptors()), maps.Collect(state.Names())
	rows := pgParameterACLUnitCapture(t, e, view, roles)
	if rows.Count() != 2 {
		t.Fatal("only actual descriptors", rows.Count())
	}
	seen := make(map[string]bool)
	for _, row := range rows.Anonymous {
		name, err := row[1].Text()
		if err != nil || seen[name] || (name != "lc_messages" && name != "pacl_unit.custom") {
			t.Fatal("canonical membership", name, err)
		}
		seen[name] = true
		address := view.NameAddress(ids.NameKey{ClassID: ids.ParameterClassID, Name: name})
		id, err := row[0].OID()
		if err != nil || id == 0 || ids.OID(id) != address.ObjectID || address.ClassID == ids.RelationClassID {
			t.Fatal("actual entry identity", address, id, err)
		}
		want := map[uint32][3]uint32{10: {10, 12288, 0}, uint32(reader.ID()): {10, 12288, 12288}}
		if name == "lc_messages" {
			want[0] = [3]uint32{10, 4096, 0}
		}
		pgParameterACLUnitEntries(t, e, row[2], want)
	}
	if e.Catalog.State != state || e.Catalog.NextOID() != nextOID || e.Catalog.NextRevision() != revision || !maps.Equal(descriptors, maps.Collect(state.Descriptors())) || !maps.Equal(names, maps.Collect(state.Names())) {
		t.Fatal("capture mutated owner roots/frontiers")
	}
	d, ref := pgParameterACLUnitSource(t, e, view)
	if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: view, Roles: engine.New().Roles(), Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGParameterACL); err == nil || rows != nil {
		t.Fatal("foreign roles accepted", err)
	}
	address := view.NameAddress(ids.NameKey{ClassID: ids.ParameterClassID, Name: "lc_messages"})
	corrupt := *view.MustParameter(address)
	corrupt.Owner = authorization.PrincipalRef{}
	broken := catalog.CloneState(view.State())
	broken.SetDescriptor(address, &corrupt)
	if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.Catalog.Read(broken), Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGParameterACL); err == nil || rows != nil {
		t.Fatal("invalid owner accepted", err)
	}
	corrupt.Owner = e.RoleStore.Domain.Principal(10)
	corrupt.ACL.Entries = append([]authorization.ACLEntry(nil), corrupt.ACL.Entries...)
	corrupt.ACL.Entries[0].Grantor = engine.New().RoleStore.Domain.Principal(10)
	if rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.Catalog.Read(broken), Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGParameterACL); err == nil || rows != nil {
		t.Fatal("foreign grantor accepted", err)
	}
	// Real owner operations, not synthetic parameter rows, produce explicit {}.
	seed := parameterSpaceRequest(parser.ObjectGrantKindParameter, "pacl_unit.empty")
	seed.GrantOption = false
	seed.Privileges = []parser.GrantPrivilege{{Name: "set"}}
	seed.Grantees = []parser.GrantGrantee{{Public: true}}
	if err := applyObjectGrantUnit(e, op, seed); err != nil {
		t.Fatal(err)
	}
	emptyAddress := e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ParameterClassID, Name: "pacl_unit.empty"})
	seed.Revoke = true
	seed.Privileges = []parser.GrantPrivilege{{All: true}}
	seed.Grantees = []parser.GrantGrantee{{Role: parser.RoleSpec{Name: "postgres"}}}
	if err := applyObjectGrantUnit(e, op, seed); err != nil {
		t.Fatal(err)
	}
	seed.Grantees = []parser.GrantGrantee{{Public: true}}
	if err := applyObjectGrantUnit(e, op, seed); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range pgParameterACLUnitCapture(t, e, e.CatalogRead(), e.Roles()).Anonymous {
		name, _ := row[1].Text()
		if name == "pacl_unit.empty" {
			found = true
			id, _ := row[0].OID()
			if ids.OID(id) != emptyAddress.ObjectID {
				t.Fatal("empty identity changed")
			}
			pgParameterACLUnitEntries(t, e, row[2], map[uint32][3]uint32{})
		}
	}
	if !found {
		t.Fatal("explicit empty elided")
	}
	seed.Revoke = false
	seed.Grantees = []parser.GrantGrantee{{Role: parser.RoleSpec{Name: "postgres"}}}
	if err := applyObjectGrantUnit(e, op, seed); err != nil {
		t.Fatal(err)
	}
	if _, exists := e.Catalog.State.Find(emptyAddress); exists {
		t.Fatal("baseline not removed")
	}
	implicit, err := pgcatalog.ClassACL(&e.Catalog.Owner, roles, d.Columns[2].Usage.Type, authorization.ACLValue{})
	if err != nil || !implicit.IsNull() {
		t.Fatal("implicit carrier", implicit, err)
	}
}

func TestPGParameterACLSnapshot(t *testing.T) {
	e, op, reader := pgParameterACLUnitFixture(t)
	request := parameterSpaceRequest(parser.ObjectGrantKindParameter, "pacl_unit.snapshot")
	request.GrantOption = false
	request.Privileges = []parser.GrantPrivilege{{Name: "set"}}
	if err := applyObjectGrantUnit(e, op, request); err != nil {
		t.Fatal(err)
	}
	writer, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if scope != nil {
			if err := scope.Finish(nil); err != nil {
				t.Error(err)
			}
		}
	}()
	e.Mu.Lock()
	err = e.CaptureCommentSnapshotLocked(scope)
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	before, roles := scope.Inquiry.CommentCatalog, core.InquiryCommentRoles(&scope.Inquiry)
	_, ref := pgParameterACLUnitSource(t, e, before)
	address := before.NameAddress(ids.NameKey{ClassID: ids.ParameterClassID, Name: "pacl_unit.snapshot"})
	old := before.MustParameter(address)
	request.Privileges = []parser.GrantPrivilege{{All: true}}
	request.GrantOption = true
	if err := applyObjectGrantUnit(e, writer, request); err != nil {
		t.Fatal(err)
	}
	if e.Catalog.State == before.State() || e.RoleStore.Published == core.InquiryDeparseAuth(&scope.Inquiry).RoleRecord {
		t.Fatal("distinguishing live publication missing")
	}
	e.Mu.Lock()
	captured, err := core.EngineOpenRelationSourceAndUnlock(e, scope, ref, op.RoleState().CurrentUser, plan.RowMark{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if captured.Count() != 1 {
		t.Fatal("old capture membership")
	}
	pgParameterACLUnitEntries(t, e, captured.Anonymous[0][2], map[uint32][3]uint32{10: {10, 12288, 0}, uint32(reader.ID()): {10, 4096, 0}})
	current := pgParameterACLUnitCapture(t, e, e.CatalogRead(), e.Roles())
	pgParameterACLUnitEntries(t, e, current.Anonymous[0][2], map[uint32][3]uint32{10: {10, 12288, 0}, uint32(reader.ID()): {10, 12288, 12288}})
	oldID, _ := captured.Anonymous[0][0].OID()
	newID, _ := current.Anonymous[0][0].OID()
	if oldID != newID || before.Get(address) != old || old.Name() != "pacl_unit.snapshot" || len(old.ACL.Entries) != 2 {
		t.Fatal("immutable identity/root")
	}
	retained := &exec.FinalRows{}
	if err := regobj.CaptureACLItemOutputValue(retained, regobj.ACLItemOutput{CatalogOwner: &e.Catalog.Owner, Roles: roles}, captured.Anonymous[0][2]); err != nil {
		t.Fatal(err)
	}
	request.Revoke, request.GrantOption = true, false
	if err := applyObjectGrantUnit(e, writer, request); err != nil {
		t.Fatal(err)
	}
	if rows := pgParameterACLUnitCapture(t, e, e.CatalogRead(), e.Roles()); rows.Count() != 0 {
		t.Fatal("fresh removal")
	}
	if rows := pgParameterACLUnitCapture(t, e, before, roles); rows.Count() != 1 {
		t.Fatal("old root removed")
	}
	if err := scope.Finish(nil); err != nil {
		t.Fatal(err)
	}
	scope = nil
	if err := engine.Reset(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if name, err := retained.FormatACLRole(&e.RoleStore.ACLAuthority, uint32(reader.ID())); err != nil || name != "grant_reader" {
		t.Fatal("retained display authority", name, err)
	}
	pgParameterACLUnitEntries(t, e, captured.Anonymous[0][2], map[uint32][3]uint32{10: {10, 12288, 0}, uint32(reader.ID()): {10, 4096, 0}})
}

// Cancel a real context after an initially successful progress observation.
// No goroutines, sleeps, fabricated Err result or production hook is needed.
// Calibration places cancellation within a scan, not at its entry boundary;
// assertions concern cancellation/recovery, never an exact polling count.
type aclValuesScanContext struct {
	context.Context
	cancel       context.CancelFunc
	calls, after int
	observe      func()
}

func (c *aclValuesScanContext) Err() error {
	err := c.Context.Err()
	c.calls++
	if c.cancel != nil && c.calls == c.after && err == nil {
		if c.observe != nil {
			c.observe()
		}
		c.cancel()
	}
	return err
}

func TestPGParameterACLCancellation(t *testing.T) {
	e, op, _ := pgParameterACLUnitFixture(t)
	if err := applyObjectGrantUnit(e, op, parameterSpaceRequest(parser.ObjectGrantKindParameter, "pacl_unit.cancel")); err != nil {
		t.Fatal(err)
	}
	catalog, roles := e.CatalogRead(), e.Roles()
	d, ref := pgParameterACLUnitSource(t, e, catalog)
	state, oid, revision := e.Catalog.State, e.Catalog.NextOID(), e.Catalog.NextRevision()
	for _, after := range []int{0, 3, catalog.DescriptorCount()} {
		ctx, cancel := context.WithCancel(context.Background())
		if after == 0 {
			cancel()
		}
		during := &aclValuesScanContext{Context: ctx, cancel: cancel, after: after}
		rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: during, Catalog: catalog, Roles: roles, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e})}, capturePGParameterACL)
		cancel()
		if rows != nil || !errors.Is(err, context.Canceled) {
			t.Fatal("partial/canceled capture", after, rows, err)
		}
		if e.Catalog.State != state || e.Catalog.NextOID() != oid || e.Catalog.NextRevision() != revision {
			t.Fatal("cancellation mutated roots")
		}
	}
	if rows := pgParameterACLUnitCapture(t, e, catalog, roles); rows.Count() != 1 {
		t.Fatal("capture did not recover")
	}
}

func pgParameterACLUnitQuery(columns ...string) *parser.Select {
	q := &parser.Select{From: &parser.TableReference{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "pg_catalog"}, {Text: "pg_parameter_acl"}}}}}
	for _, name := range columns {
		if name == "*" {
			q.Targets = append(q.Targets, parser.StarExpr{})
		} else {
			q.Targets = append(q.Targets, parser.ColumnExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: name}}}})
		}
	}
	return q
}

func TestPGParameterACLAuthorization(t *testing.T) {
	e, ownerOp, _ := pgParameterACLUnitFixture(t)
	observer := roleAttributeCreate(t, e, ownerOp, "pacl_observer", true, parser.RoleOptions{}).Ref
	if err := applyObjectGrantUnit(e, ownerOp, parameterSpaceRequest(parser.ObjectGrantKindParameter, "pacl_unit.visible")); err != nil {
		t.Fatal(err)
	}
	op, done := enginetest.RoleOperation(t, e, "pacl_observer")
	defer done()
	if op.RoleState().CurrentUser != observer {
		t.Fatal("observer authority")
	}
	star, oid := pgParameterACLUnitQuery("*"), pgParameterACLUnitQuery("oid")
	held, err := e.Describe(op, star)
	if err != nil {
		t.Fatal(err)
	}
	oidHeld, err := e.Describe(op, oid)
	if err != nil {
		t.Fatal(err)
	}
	publish := func(table, column bool) {
		base := e.CatalogRead()
		d, _ := pgParameterACLUnitSource(t, e, base)
		next := *d
		next.ObjectRevision++
		next.Security.ACL = authorization.ACLValue{Explicit: true}
		next.Security.ColumnACL = nil
		entry := authorization.ACLEntry{Grantor: d.Owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.SelectPrivilege}
		if table {
			next.Security.ACL.Entries = []authorization.ACLEntry{entry}
		}
		if column {
			next.Security.ColumnACL = map[int32]authorization.ACLValue{1: {Explicit: true, Entries: []authorization.ACLEntry{entry}}}
		}
		stage := e.BeginCatalogStage(base)
		defer e.DiscardCatalogStage(stage)
		if err := stage.Replace(&next); err != nil {
			t.Fatal(err)
		}
		publication, err := e.ValidateCatalogStage(context.Background(), stage)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := enginetest.PublishCatalog(e, publication, core.PublishToken{Epoch: base.Epoch()}); err != nil {
			t.Fatal(err)
		}
	}
	execute := func(q *parser.Select, description *core.Description, denied bool, count int) {
		t.Helper()
		scope, err := e.StartStatement(op)
		if err != nil {
			t.Fatal(err)
		}
		scope.Expected = description
		result, executeErr := scope.Execute(q, 0, nil)
		err = scope.Finish(executeErr)
		if denied {
			var diagnostic *sqlstate.Error
			want := sqlstate.New("42501", "permission denied for table pg_parameter_acl")
			if !errors.As(err, &diagnostic) || !reflect.DeepEqual(diagnostic, want) {
				t.Fatal("current execution denial", err)
			}
			if result.Rows != nil {
				result.Rows.Close()
				t.Fatal("denied rows published")
			}
			return
		}
		if err != nil || result.Rows == nil {
			t.Fatal("ordinary observer", err)
		}
		defer result.Rows.Close()
		seen := 0
		for {
			next, err := result.Rows.Next(context.Background(), make([]sqltype.Value, len(result.Rows.Schema())))
			if err != nil {
				t.Fatal(err)
			}
			if !next {
				break
			}
			seen++
		}
		if seen != count {
			t.Fatal("unfiltered observer membership", seen, count)
		}
	}
	execute(star, &held, false, 1)
	publish(false, false)
	defer publish(true, false)
	execute(star, &held, true, 0)
	execute(oid, &oidHeld, true, 0)
	execute(pgParameterACLUnitQuery("parname"), nil, true, 0)
	execute(pgParameterACLUnitQuery("paracl"), nil, true, 0)
	noRows := pgParameterACLUnitQuery("*")
	noRows.Where = parser.LiteralExpr{Value: parser.Value{Kind: parser.BooleanValue, Boolean: false}}
	execute(noRows, nil, true, 0)
	limit := pgParameterACLUnitQuery("*")
	limit.Bounds = &parser.QueryBounds{Count: parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: 0}}}
	execute(limit, nil, true, 0)
	publish(false, true)
	execute(oid, &oidHeld, false, 1)
	execute(star, &held, true, 0)
	execute(pgParameterACLUnitQuery("parname"), nil, true, 0)
	publish(false, false)
	execute(oid, &oidHeld, true, 0)
	publish(false, true)
	execute(oid, &oidHeld, false, 1)
	publish(true, false)
	execute(star, &held, false, 1)
	request := parameterSpaceRequest(parser.ObjectGrantKindParameter, "pacl_unit.visible")
	request.Revoke, request.GrantOption = true, false
	if err := applyObjectGrantUnit(e, ownerOp, request); err != nil {
		t.Fatal(err)
	}
	publish(false, false)
	execute(star, &held, true, 0)
	execute(noRows, nil, true, 0)
	execute(limit, nil, true, 0)
	publish(true, false)
	execute(star, &held, false, 0)
}
