package enginetests_test

import (
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

type tablePrivilegesFixture struct {
	f        defaultUnitFixture
	state    *catalog.State
	relation *catalog.Relation
}

func newTablePrivilegesFixture(t *testing.T) tablePrivilegesFixture {
	t.Helper()
	f := newDefaultUnitFixture(t)
	state := catalog.CloneState(f.e.Catalog.State)
	relation := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20521}, ObjectNamespace: f.schema, ObjectName: "tp_unit", ObjectRevision: 1, Owner: f.owner, RelationKind: catalog.TableRelation, Security: catalog.RelationSecurity{ACL: authorization.ACLValue{Explicit: true}}}
	state.SetDescriptor(relation.Address(), relation)
	return tablePrivilegesFixture{f, state, relation}
}
func (f tablePrivilegesFixture) input(t *testing.T, state *catalog.State, actor authorization.PrincipalRef) pgcatalog.Input {
	t.Helper()
	view := f.f.e.Catalog.Read(state)
	auth := dtpUnitAuthority(t, f.f, view)
	auth.State.CurrentUser = actor
	source := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.TablePrivilegesOID})
	return pgcatalog.Input{Context: t.Context(), Catalog: view, Roles: auth.Roles, CatalogOwner: view.CatalogOwner(), Ref: view.CatalogOwner().Domain.Ref(view.Epoch(), source.Address()), Source: source, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Auth: auth, Database: "unit_database"})}
}
func tablePrivilegesRows(t *testing.T, in pgcatalog.Input) [][]sqltype.Value {
	t.Helper()
	produce, ok := pgcatalog.ProducerFor(pgcatalog.TablePrivilegesOID)
	if !ok {
		t.Fatal("missing table_privileges producer")
	}
	captured, err := catalogrt.CaptureRows(in, produce)
	if err != nil {
		t.Fatal(err)
	}
	defer captured.Close()
	if captured.Ref != in.Ref || captured.View != nil || captured.Anonymous == nil {
		t.Fatal("anonymous source identity", captured)
	}
	for _, row := range captured.Anonymous {
		if len(row) != 8 {
			t.Fatal("projection width", row)
		}
		for i, value := range row {
			if value.IsNull() || value.Type() != in.Source.Columns[i].Usage.Type || !value.ValidResult(in.Source.Columns[i].Usage) {
				t.Fatal("source-owned domain carrier", i, value)
			}
			base, err := value.BaseValue()
			if err != nil {
				t.Fatal(err)
			}
			want := sqltype.Name
			if i >= 5 {
				want = sqltype.VarChar
			}
			authority, ok := in.Catalog.LookupType(want)
			if !ok || base.Type() != authority {
				t.Fatal("captured base authority", i, base)
			}
		}
	}
	return captured.Anonymous
}
func tablePrivilegesBag(t *testing.T, rows [][]sqltype.Value) map[[8]string]int {
	t.Helper()
	bag := make(map[[8]string]int)
	for _, row := range rows {
		var values [8]string
		for i, value := range row {
			base, err := value.BaseValue()
			if err != nil {
				t.Fatal(err)
			}
			values[i], err = base.Text()
			if err != nil {
				t.Fatal(err)
			}
		}
		if values[4] == "tp_unit" {
			bag[values]++
		}
	}
	return bag
}
func tablePrivilegesWant(grantor, grantee, privilege, option string) [8]string {
	hierarchy := "NO"
	if privilege == "SELECT" {
		hierarchy = "YES"
	}
	return [8]string{grantor, grantee, "unit_database", "default_schema", "tp_unit", privilege, option, hierarchy}
}
func (f tablePrivilegesFixture) check(t *testing.T, state *catalog.State, actor authorization.PrincipalRef, want ...[8]string) {
	t.Helper()
	bag := make(map[[8]string]int)
	for _, row := range want {
		bag[row]++
	}
	got := tablePrivilegesBag(t, tablePrivilegesRows(t, f.input(t, state, actor)))
	if !reflect.DeepEqual(got, bag) {
		t.Fatalf("grants=%v want=%v", got, bag)
	}
}
func TestInfoTablePrivilegesDescriptorAndDomains(t *testing.T) {
	f := newTablePrivilegesFixture(t)
	in := f.input(t, f.state, f.f.reader)
	if rows := tablePrivilegesRows(t, in); rows == nil || len(tablePrivilegesBag(t, rows)) != 0 {
		t.Fatal("reader should have nonnil empty rows", rows)
	}
	source := in.Source
	if source.Address().ObjectID != 16200 || source.Namespace().ObjectID != 13229 || source.RowType == 0 || !source.VirtualView || source.RelationKind != catalog.CatalogRelation {
		t.Fatal("view identity", source)
	}
	names := [8]string{"grantor", "grantee", "table_catalog", "table_schema", "table_name", "privilege_type", "is_grantable", "with_hierarchy"}
	for i, column := range source.Columns {
		domain, base := sqltype.ID(13248), sqltype.Name
		if i == 5 {
			domain, base = 13246, sqltype.VarChar
		}
		if i >= 6 {
			domain, base = 13256, sqltype.VarChar
		}
		captured, ok := in.Catalog.LookupType(domain)
		if !ok || column.Name != names[i] || !column.Nullable || !column.NullabilityKnown || column.OriginTable != 16200 || column.OriginAttribute != int16(i+1) || column.DeclaredDimensions != 0 || column.Usage.Typmod != -1 || column.Usage.Collation.ID != 950 || column.Usage.Type != captured || column.Usage.Type.BaseType().ID() != base {
			t.Fatal("column contract", i, column)
		}
	}
	acl := source.Security.ACL
	if !acl.Explicit || len(acl.Entries) != 1 || !acl.Entries[0].Grantee.Public || acl.Entries[0].Privileges != authorization.SelectPrivilege {
		t.Fatal("PUBLIC SELECT", acl)
	}
	row, ok := in.Catalog.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(source.RowType)})
	if !ok || row.OwningRelation != source.Address() || row.Array == 0 {
		t.Fatal("row backlink", row)
	}
	array, ok := in.Catalog.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(row.Array)})
	if !ok || array.OwningRelation != source.Address() || array.SQLType.Element() != row.SQLType {
		t.Fatal("array backlink", array)
	}
	// Clear every actual origin to exercise the producer's successful empty
	// publication rather than merely a SQL predicate over populated system ACLs.
	empty := catalog.CloneState(f.state)
	for _, descriptor := range in.Catalog.Descriptors() {
		if relation, ok := descriptor.(*catalog.Relation); ok {
			copy := *relation
			copy.Security.ACL = authorization.ACLValue{Explicit: true}
			empty.SetDescriptor(copy.Address(), &copy)
		}
	}
	produce, _ := pgcatalog.ProducerFor(pgcatalog.TablePrivilegesOID)
	if rows, err := produce(f.input(t, empty, f.f.reader)); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal("successful empty capture", rows, err)
	}
}

func TestInfoTablePrivilegesOriginsAndVisibility(t *testing.T) {
	t.Run("duplicate_origin_bag", func(t *testing.T) {
		f := newTablePrivilegesFixture(t)
		relation := *f.relation
		entry := defaultUnitReaderEntry(f.f, authorization.SelectPrivilege, 0)
		relation.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{entry, entry}}
		f.state.SetDescriptor(relation.Address(), &relation)
		row := tablePrivilegesWant("default_owner", "default_reader", "SELECT", "NO")
		f.check(t, f.state, f.f.reader, row, row)
	})
	t.Run("absent_empty_seven_masks", func(t *testing.T) {
		f := newTablePrivilegesFixture(t)
		f.check(t, f.state, f.f.owner)
		relation := *f.relation
		relation.Security.ACL = authorization.ACLValue{}
		f.state.SetDescriptor(relation.Address(), &relation)
		var baseline [][8]string
		for _, privilege := range []string{"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE", "REFERENCES", "TRIGGER"} {
			baseline = append(baseline, tablePrivilegesWant("default_owner", "default_owner", privilege, "YES"))
		}
		f.check(t, f.state, f.f.owner, baseline...)
		relation.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{defaultUnitReaderEntry(f.f, authorization.TableGrantPrivileges, authorization.UpdatePrivilege)}}
		f.state.SetDescriptor(relation.Address(), &relation)
		var want [][8]string
		for _, privilege := range []string{"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE", "REFERENCES", "TRIGGER"} {
			option := "NO"
			if privilege == "UPDATE" {
				option = "YES"
			}
			want = append(want, tablePrivilegesWant("default_owner", "default_reader", privilege, option))
		}
		f.check(t, f.state, f.f.reader, want...)
	})
	t.Run("kinds_zero_width_no_column_expansion", func(t *testing.T) {
		for _, kind := range []catalog.RelationKind{catalog.TableRelation, catalog.ViewRelation, catalog.ForeignRelation, catalog.PartitionedRelation, catalog.CatalogRelation, catalog.SequenceRelation, catalog.MaterializedViewRelation, catalog.IndexRelation, catalog.CompositeRelation} {
			t.Run(fmt.Sprint(kind), func(t *testing.T) {
				f := newTablePrivilegesFixture(t)
				relation := *f.relation
				relation.RelationKind = kind
				relation.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{defaultUnitReaderEntry(f.f, authorization.SelectPrivilege, 0)}}
				relation.Security.ColumnACL = map[int32]authorization.ACLValue{1: {Explicit: true, Entries: []authorization.ACLEntry{defaultUnitReaderEntry(f.f, authorization.UpdatePrivilege, 0)}}}
				f.state.SetDescriptor(relation.Address(), &relation)
				var want [][8]string
				switch kind {
				case catalog.TableRelation, catalog.ViewRelation, catalog.ForeignRelation, catalog.PartitionedRelation, catalog.CatalogRelation:
					want = [][8]string{tablePrivilegesWant("default_owner", "default_reader", "SELECT", "NO")}
				}
				f.check(t, f.state, f.f.reader, want...)
				relation.Security.ACL = authorization.ACLValue{Explicit: true}
				f.state.SetDescriptor(relation.Address(), &relation)
				f.check(t, f.state, f.f.reader)
			})
		}
	})
	t.Run("separate_origins_owner_authority", func(t *testing.T) {
		f := newTablePrivilegesFixture(t)
		relation := *f.relation
		first := defaultUnitReaderEntry(f.f, authorization.SelectPrivilege, 0)
		second := first
		second.Grantor = f.f.member
		relation.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{first, second}}
		f.state.SetDescriptor(relation.Address(), &relation)
		a := tablePrivilegesWant("default_owner", "default_reader", "SELECT", "NO")
		b := tablePrivilegesWant("default_member", "default_reader", "SELECT", "NO")
		f.check(t, f.state, f.f.reader, a, b)
		f.check(t, f.state, f.f.owner, a)
		f.check(t, f.state, f.f.member, a, b)
		roles := cloneRoleFixture(f.f.e.RoleStore.Published)
		enginetest.SetFixtureEdges(roles, []authorization.Membership{{Role: f.f.owner, Member: f.f.reader, Grantor: f.f.e.Roles().LookupRef("postgres"), Inherit: true}})
		f.f.e.RoleStore.PublishLocked(roles)
		a[6], b[6] = "YES", "YES"
		f.check(t, f.state, f.f.reader, a, b)
		setOnly := cloneRoleFixture(roles)
		enginetest.SetFixtureEdges(setOnly, []authorization.Membership{{Role: f.f.owner, Member: f.f.reader, Grantor: f.f.e.Roles().LookupRef("postgres"), Set: true, Admin: true}})
		f.f.e.RoleStore.PublishLocked(setOnly)
		a[6], b[6] = "NO", "NO"
		f.check(t, f.state, f.f.reader, a, b)
		power := cloneRoleFixture(setOnly)
		reader := fixtureRole(power, f.f.reader)
		reader.Superuser = true
		putFixtureRole(power, reader)
		f.f.e.RoleStore.PublishLocked(power)
		a[6], b[6] = "YES", "YES"
		f.check(t, f.state, f.f.reader, a, b)
	})
	t.Run("public_and_superuser_attribute", func(t *testing.T) {
		f := newTablePrivilegesFixture(t)
		relation := *f.relation
		relation.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantor: f.f.owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.SelectPrivilege}}}
		f.state.SetDescriptor(relation.Address(), &relation)
		public := tablePrivilegesWant("default_owner", "PUBLIC", "SELECT", "NO")
		f.check(t, f.state, f.f.reader, public)
		in := f.input(t, f.state, f.f.reader)
		in.Source = in.Catalog.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.InfoRoleTableGrantsOID})
		in.Ref = in.CatalogOwner.Domain.Ref(in.Catalog.Epoch(), in.Source.Address())
		sister, ok := pgcatalog.ProducerFor(pgcatalog.InfoRoleTableGrantsOID)
		if !ok {
			t.Fatal("missing sister producer")
		}
		rows, err := sister(in)
		if err != nil || len(tablePrivilegesBag(t, rows)) != 0 {
			t.Fatal("sister must hide unrelated PUBLIC origin", rows, err)
		}
		f.check(t, f.state, f.f.owner, public)
		f.check(t, f.state, f.f.member, public)
		f.check(t, f.state, f.f.e.Roles().LookupRef("postgres"), public)
		roles := cloneRoleFixture(f.f.e.RoleStore.Published)
		power := fixtureRole(roles, f.f.reader)
		power.Superuser = true
		putFixtureRole(roles, power)
		enginetest.SetFixtureEdges(roles, []authorization.Membership{{Role: f.f.reader, Member: f.f.member, Grantor: f.f.e.Roles().LookupRef("postgres"), Inherit: true}})
		f.f.e.RoleStore.PublishLocked(roles)
		f.check(t, f.state, f.f.member, public)
		f.check(t, f.state, f.f.reader, public)
		// Membership in a superuser does not confer its observer attribute:
		// this origin's endpoints are outside the member's enabled closure.
		relation.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantor: f.f.owner, Grantee: authorization.ACLGrantee{Role: f.f.owner}, Privileges: authorization.UpdatePrivilege}}}
		f.state.SetDescriptor(relation.Address(), &relation)
		f.check(t, f.state, f.f.member)
		f.check(t, f.state, f.f.reader, tablePrivilegesWant("default_owner", "default_owner", "UPDATE", "YES"))
	})
}
