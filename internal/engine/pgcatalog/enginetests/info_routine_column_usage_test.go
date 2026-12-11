package enginetests_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/hostroutine"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

func TestInfoRoutineColumnUsageProducer(t *testing.T) {
	f := newDefaultUnitFixture(t)
	produce, ok := pgcatalog.ProducerFor(pgcatalog.InfoRoutineColumnUsageOID)
	if !ok {
		t.Fatal("missing producer")
	}
	state := catalog.CloneState(f.e.Catalog.State)
	integer, _ := f.e.CatalogRead().LookupType(sqltype.Int4)
	table := &catalog.Relation{ObjectAddress: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 23000}, ObjectNamespace: f.schema, ObjectName: "usage_table", ObjectRevision: 1, Owner: f.owner, RelationKind: catalog.TableRelation, Attributes: []int32{1, 3}, Columns: []catalog.Column{{Name: "a", Usage: integer.Usage()}, {Name: "c", Usage: integer.Usage()}}}
	rowType, err := sqltype.Composite(23001, "usage_table", "default_schema.usage_table", 0, []sqltype.CompositeMember{{Attribute: 1, Name: "a", Usage: integer.Usage()}, {Attribute: 3, Name: "c", Usage: integer.Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	table.RowType = rowType.ID()
	state.SetDescriptor(table.Address(), table)
	typ := &catalog.Type{SQLType: rowType, ObjectNamespace: f.schema, ObjectRevision: 1, OwningRelation: table.Address()}
	state.SetDescriptor(typ.Address(), typ)
	dep := func(sub int32) catalog.ExpressionDependency {
		a := table.Address()
		a.SubID = sub
		return catalog.ExpressionDependency{Ref: f.e.Catalog.Domain.Ref(state.Epoch(), a), Revision: 1}
	}
	program := func(deps ...catalog.ExpressionDependency) *stored.RoutineProgram {
		return stored.NewRoutineProgram([]stored.RuleAction{stored.NewRuleAction(stored.RuleActionParts{Binding: analyze.Binding{Dependencies: deps}})})
	}
	view := f.e.Catalog.Read(state)
	defaults, err := stored.NewRoutineDefaults(t.Context(), view, nil, []expr.Expr{plan.FieldExpr{Info: expr.Info{Usage: integer.Usage()}, Base: plan.LiteralExpr{Info: expr.Info{Usage: rowType.Usage()}, Value: sqltype.Null(rowType)}, Attribute: 1}})
	if err != nil {
		t.Fatal(err)
	}
	routine := &catalog.Procedure{ObjectAddress: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 23002}, ObjectNamespace: f.schema, ObjectName: "usage_routine", ObjectRevision: 1, Owner: f.owner, SQL: &proc.Definition{Standard: true}, SQLBody: program(dep(1), dep(3)), SQLDefaults: defaults}
	state.SetDescriptor(routine.Address(), routine)
	view = f.e.Catalog.Read(state)
	auth := dtpUnitAuthority(t, f, view)
	sourceAddress := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.InfoRoutineColumnUsageOID}
	input := func(v catalog.Read, a core.AuthorizationView) pgcatalog.Input {
		owner := v.CatalogOwner()
		return pgcatalog.Input{Context: t.Context(), Catalog: v, Roles: a.Roles, CatalogOwner: owner, Ref: owner.Domain.Ref(v.Epoch(), sourceAddress), Source: v.MustRelation(sourceAddress), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Auth: a, Database: "captured_database"})}
	}
	checkRows := func(t *testing.T, in pgcatalog.Input, specificName string, columns ...string) [][]sqltype.Value {
		t.Helper()
		captured, err := catalogrt.CaptureRows(in, produce)
		if err != nil {
			t.Fatal(err)
		}
		defer captured.Close()
		if captured.Ref != in.Ref || captured.View != nil || captured.Anonymous == nil {
			t.Fatal("capture identity/empty", captured)
		}
		got, want := map[string]int{}, map[string]int{}
		for _, name := range columns {
			want[name]++
		}
		for _, row := range captured.Anonymous {
			if len(row) != 10 {
				t.Fatal("width", row)
			}
			for i, value := range row {
				column := in.Source.Columns[i]
				if value.Type() != column.Usage.Type || value.Type().ID() != 13248 || value.IsNull() || !value.ValidResult(column.Usage) || !column.Nullable || !column.NullabilityKnown || column.OriginTable != uint32(pgcatalog.InfoRoutineColumnUsageOID) || column.OriginAttribute != int16(i+1) {
					t.Fatal("domain/provenance", i, value, column)
				}
			}
			for i, text := range [9]string{"captured_database", "default_schema", specificName, "captured_database", "default_schema", "usage_routine", "captured_database", "default_schema", "usage_table"} {
				if got := infoUserMappingsUnitText(t, row[i]); got != text {
					t.Fatalf("column %d=%q want %q", i, got, text)
				}
			}
			got[infoUserMappingsUnitText(t, row[9])]++
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatal("column bag", got, want)
		}
		return captured.Anonymous
	}
	check := func(in pgcatalog.Input, columns ...string) [][]sqltype.Value {
		t.Helper()
		return checkRows(t, in, "usage_routine_23002", columns...)
	}
	captureState := func(s *catalog.State) pgcatalog.Input {
		v := f.e.Catalog.Read(s)
		a := auth
		a.Recapture(v)
		return input(v, a)
	}
	check(input(view, auth), "a", "c")
	support := dep(1)
	support.Purpose = catalog.AggregateSupportDependency
	for _, tc := range []struct {
		name        string
		body        catalog.RoutineProgram
		defaults    catalog.RoutineDefaults
		declaration bool
		want        []string
	}{
		{"body-only", program(dep(1), dep(1), dep(3)), nil, true, []string{"a", "c"}},
		{"defaults-only", nil, defaults, true, []string{"a"}},
		{"same-body-default", program(dep(1)), defaults, true, []string{"a"}},
		{"disjoint-body-default", program(dep(3)), defaults, true, []string{"a", "c"}},
		{"support-only", program(support), nil, true, nil},
		{"support-plus-direct", program(support, dep(1)), nil, true, []string{"a"}},
		{"support-body-direct-default", program(support), defaults, true, []string{"a"}},
		{"direct-plus-support", program(dep(1), support), nil, true, []string{"a"}},
		{"no-sql-declaration", program(dep(1)), defaults, false, nil},
		{"whole-relation", program(dep(0)), nil, true, nil},
		{"ctid", program(dep(-1)), nil, true, []string{"ctid"}},
		{"xmin", program(dep(-2)), nil, true, []string{"xmin"}},
		{"xmax", program(dep(-4)), nil, true, []string{"xmax"}},
		{"tableoid", program(dep(-6)), nil, true, []string{"tableoid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := catalog.CloneState(state)
			r := *routine
			r.SQLBody, r.SQLDefaults = tc.body, tc.defaults
			if !tc.declaration {
				r.SQL = nil
			}
			next.SetDescriptor(r.Address(), &r)
			check(captureState(next), tc.want...)
		})
	}
	for _, kind := range []catalog.RelationKind{catalog.TableRelation, catalog.ViewRelation, catalog.ForeignRelation, catalog.PartitionedRelation, catalog.SequenceRelation, catalog.MaterializedViewRelation, catalog.CompositeRelation, catalog.IndexRelation} {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			next := catalog.CloneState(state)
			relation := *table
			relation.RelationKind = kind
			if kind == catalog.IndexRelation {
				relation.SQLIndex = &catalog.IndexDefinition{Parent: table.Address()}
			}
			next.SetDescriptor(relation.Address(), &relation)
			if kind == catalog.SequenceRelation || kind == catalog.MaterializedViewRelation || kind == catalog.CompositeRelation || kind == catalog.IndexRelation {
				check(captureState(next))
			} else {
				check(captureState(next), "a", "c")
			}
		})
	}
	t.Run("unpinned-catalog-view", func(t *testing.T) {
		next := catalog.CloneState(state)
		relation := *table
		relation.RelationKind = catalog.CatalogRelation
		relation.CatalogView = true
		next.SetDescriptor(relation.Address(), &relation)
		checkRows(t, captureState(next), "usage_routine_23002", "a", "c")
	})
	t.Run("pinned-catalog-table", func(t *testing.T) {
		pinned := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.ClassOID})
		slot, ok := pinned.Index["relname"]
		if !ok {
			t.Fatal("missing seeded pg_class.relname")
		}
		pinnedDep := func(sub int32) catalog.ExpressionDependency {
			a := pinned.Address()
			a.SubID = sub
			return catalog.ExpressionDependency{Ref: view.Domain().Ref(view.Epoch(), a), Revision: pinned.Revision()}
		}
		next := catalog.CloneState(state)
		r := *routine
		r.SQLBody, r.SQLDefaults = program(pinnedDep(pinned.Attributes[slot]), pinnedDep(-6)), nil
		next.SetDescriptor(r.Address(), &r)
		checkRows(t, captureState(next), "usage_routine_23002")
	})
	for _, kind := range []catalog.RelationKind{catalog.TableRelation, catalog.PartitionedRelation, catalog.ForeignRelation} {
		next := catalog.CloneState(state)
		relation := *table
		relation.RelationKind = kind
		next.SetDescriptor(relation.Address(), &relation)
		r := *routine
		r.SQLBody, r.SQLDefaults = program(dep(-6)), nil
		next.SetDescriptor(r.Address(), &r)
		check(captureState(next), "tableoid")
	}
	// Dense layout before dropping unused attribute 2 and sparse layout after
	// compaction yield the same stable attributes, never slot SubID-1.
	dense := catalog.CloneState(state)
	beforeDrop := *table
	beforeDrop.Attributes = []int32{1, 2, 3}
	beforeDrop.Columns = []catalog.Column{table.Columns[0], {Name: "unused", Usage: integer.Usage()}, table.Columns[1]}
	dense.SetDescriptor(beforeDrop.Address(), &beforeDrop)
	check(captureState(dense), "a", "c")
	check(input(view, auth), "a", "c")
	overloads := catalog.CloneState(state)
	overload := *routine
	overload.ObjectAddress.ObjectID++
	overloads.SetDescriptor(overload.Address(), &overload)
	overloaded, err := catalogrt.CaptureRows(captureState(overloads), produce)
	if err != nil {
		t.Fatal(err)
	}
	pairs := map[string]int{}
	for _, row := range overloaded.Anonymous {
		pairs[infoUserMappingsUnitText(t, row[2])+"/"+infoUserMappingsUnitText(t, row[9])]++
	}
	overloaded.Close()
	if !reflect.DeepEqual(pairs, map[string]int{"usage_routine_23002/a": 1, "usage_routine_23002/c": 1, "usage_routine_23003/a": 1, "usage_routine_23003/c": 1}) {
		t.Fatal("overload identities", pairs)
	}
	nonrelation := dep(1)
	nonrelation.Ref.Address = typ.Address()
	ignored := catalog.CloneState(state)
	ignoredRoutine := *routine
	ignoredRoutine.SQLBody, ignoredRoutine.SQLDefaults = program(nonrelation), nil
	ignored.SetDescriptor(ignoredRoutine.Address(), &ignoredRoutine)
	check(captureState(ignored))
	for _, actor := range []authorization.PrincipalRef{auth.State.CurrentUser, f.owner, f.member} {
		a := auth
		a.State.CurrentUser = actor
		check(input(view, a), "a", "c")
	}
	reader := auth
	reader.State.CurrentUser = f.reader
	check(input(view, reader))
	ownedRoutine := catalog.CloneState(state)
	private := *routine
	private.Owner = f.reader
	ownedRoutine.SetDescriptor(private.Address(), &private)
	privateView := f.e.Catalog.Read(ownedRoutine)
	privateAuth := reader
	privateAuth.Recapture(privateView)
	check(input(privateView, privateAuth))
	granted := catalog.CloneState(state)
	acl := *table
	acl.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{defaultUnitReaderEntry(f, authorization.SelectPrivilege, 0)}}
	granted.SetDescriptor(acl.Address(), &acl)
	grantedView := f.e.Catalog.Read(granted)
	reader.Recapture(grantedView)
	check(input(grantedView, reader))
	retained := check(input(view, auth), "a", "c")
	changed := catalog.CloneState(state)
	renamed := *table
	renamed.Columns = append([]catalog.Column(nil), table.Columns...)
	renamed.Columns[1].Name = "renamed_c"
	renamed.ObjectRevision++
	changed.SetDescriptor(renamed.Address(), &renamed)
	check(captureState(changed), "a", "renamed_c")
	if infoUserMappingsUnitText(t, retained[0][9]) != "a" || infoUserMappingsUnitText(t, retained[1][9]) != "c" {
		t.Fatal("retained rows mutated", retained)
	}
	transferred := catalog.CloneState(state)
	moved := *table
	moved.Owner = f.reader
	moved.ObjectRevision++
	transferred.SetDescriptor(moved.Address(), &moved)
	ownerAuth := auth
	ownerAuth.State.CurrentUser = f.owner
	transferredView := f.e.Catalog.Read(transferred)
	ownerAuth.Recapture(transferredView)
	check(input(transferredView, ownerAuth))
	reader.Recapture(transferredView)
	check(input(transferredView, reader), "a", "c")
	role, ok := auth.Roles.Find(f.owner)
	if !ok {
		t.Fatal("owner")
	}
	role.Name = "renamed_owner"
	root, err := auth.RoleRecord.Root.PutDescriptor(role)
	if err != nil {
		t.Fatal(err)
	}
	advanced := auth
	advanced.RoleRecord = &access.RoleRecord{Root: root, Revision: auth.RoleRecord.Revision + 1}
	advanced.Recapture(view)
	check(input(view, advanced), "a", "c")
	// Count the immutable descriptor frontier so cancellation occurs on the
	// second edge, after the first row was actually produced, without timers.
	cancelAfterFirst := 3
	for _, descriptor := range view.Descriptors() {
		cancelAfterFirst++
		if descriptor == routine {
			break
		}
	}
	for _, ctx := range []context.Context{&dtpCancelContext{Context: context.Background(), remaining: 1}, &dtpCancelContext{Context: context.Background(), remaining: cancelAfterFirst}} {
		in := input(view, auth)
		in.Context = ctx
		if rows, err := produce(in); rows != nil || !errors.Is(err, context.Canceled) {
			t.Fatal("canceled prefix", rows, err)
		}
	}
	for _, mutate := range []func(*pgcatalog.Input){
		func(in *pgcatalog.Input) { in.CatalogOwner = &engine.New().Catalog.Owner },
		func(in *pgcatalog.Input) { in.Roles = advanced.Roles },
		func(in *pgcatalog.Input) { in.Ref.Epoch++ },
		func(in *pgcatalog.Input) { in.Ref = new(ids.Domain).Ref(view.Epoch(), sourceAddress) },
		func(in *pgcatalog.Input) { copy := *in.Source; in.Source = &copy },
		func(in *pgcatalog.Input) {
			a := auth
			a.RoleRecord = nil
			in.Runtime = core.NewCatalogRuntime(core.CatalogRuntimeFields{Auth: a})
		},
		func(in *pgcatalog.Input) {
			a := auth
			a.State.CurrentUser = f.e.RoleStore.Domain.Principal(99999)
			in.Runtime = core.NewCatalogRuntime(core.CatalogRuntimeFields{Auth: a})
		},
	} {
		in := input(view, auth)
		mutate(&in)
		if rows, err := produce(in); rows != nil || err == nil {
			t.Fatal("invalid capture accepted", rows, err)
		}
	}
	for _, malformed := range []string{"width", "domain", "foreign-domain", "missing-relation", "table-namespace", "routine-namespace", "dropped-attribute", "nil-domain", "foreign-after-duplicate", "stale-after-duplicate", "view-tableoid"} {
		t.Run(malformed, func(t *testing.T) {
			next := catalog.CloneState(state)
			r := *routine
			r.SQLDefaults = nil
			switch malformed {
			case "width", "domain", "foreign-domain":
				copy := *view.MustRelation(sourceAddress)
				copy.Columns = append([]catalog.Column(nil), copy.Columns...)
				if malformed == "width" {
					copy.Columns = copy.Columns[:9]
				} else {
					copy.Columns[0].Usage.Type = integer
				}
				if malformed == "foreign-domain" {
					name, _ := view.LookupType(sqltype.Name)
					domain, err := sqltype.Domain(13248, "sql_identifier", "information_schema.sql_identifier", name.Usage())
					if err != nil {
						t.Fatal(err)
					}
					copy.Columns[0].Usage.Type = domain
				}
				next.SetDescriptor(copy.Address(), &copy)
			case "table-namespace":
				copy := *table
				copy.ObjectNamespace.ObjectID = 999999
				next.SetDescriptor(copy.Address(), &copy)
			case "routine-namespace":
				r.ObjectNamespace.ObjectID = 999999
			case "dropped-attribute":
				r.SQLBody = program(dep(1), dep(2))
			case "missing-relation":
				d := dep(1)
				d.Ref.Address.ObjectID = 999999
				r.SQLBody = program(dep(1), d)
			case "nil-domain":
				d := dep(1)
				d.Ref = ids.ObjectRef{Address: d.Ref.Address, Epoch: view.Epoch()}
				r.SQLBody = program(dep(1), d)
			case "foreign-after-duplicate":
				d := dep(1)
				d.Ref = new(ids.Domain).Ref(view.Epoch(), d.Ref.Address)
				r.SQLBody = program(dep(1), d)
			case "stale-after-duplicate":
				d := dep(1)
				d.Ref.Epoch++
				r.SQLBody = program(dep(1), d)
			case "view-tableoid":
				copy := *table
				copy.RelationKind = catalog.ViewRelation
				next.SetDescriptor(copy.Address(), &copy)
				r.SQLBody = program(dep(1), dep(-6))
			}
			next.SetDescriptor(r.Address(), &r)
			if rows, err := produce(captureState(next)); rows != nil || err == nil {
				t.Fatal("malformed capture accepted", rows, err)
			}
		})
	}
	for _, sub := range []int32{-3, -5, -7} {
		next := catalog.CloneState(state)
		r := *routine
		r.SQLDefaults = nil
		r.SQLBody = program(dep(1), dep(sub))
		next.SetDescriptor(r.Address(), &r)
		if rows, err := produce(captureState(next)); rows != nil || err == nil {
			t.Fatal("unsupported negative", sub, rows, err)
		}
	}
	empty := f.e.Catalog.Read(catalog.CloneState(f.e.Catalog.State))
	emptyAuth := auth
	emptyAuth.Recapture(empty)
	check(input(empty, emptyAuth))
	if rows, err := produce(input(empty, emptyAuth)); err != nil || rows == nil || len(rows) != 0 {
		t.Fatal("producer empty contract", rows, err)
	}
	t.Run("host-default", func(t *testing.T) {
		f := newDefaultUnitFixture(t)
		runtime, err := hostroutine.New(enginetest.HostOwnerDefinition(nil))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.e.InstallHostDefinitions([]*hostroutine.Runtime{runtime}); err != nil {
			t.Fatal(err)
		}
		// Use normal DDL to bind the default against a live composite field and
		// admit the registered program, rather than fabricating a HostRoutine.
		session := enginetest.StartSession(t, f.e, nil)
		for _, ddl := range []string{
			"CREATE EXTENSION hstore",
			"CREATE TABLE default_schema.usage_table(a public.hstore)",
			"CREATE FUNCTION default_schema.usage_routine(v public.hstore DEFAULT (NULL::default_schema.usage_table).a) RETURNS public.hstore LANGUAGE owner_host TRANSFORM FOR TYPE public.hstore AS 'increment'",
		} {
			enginetest.SessionSQL(t, session, ddl)
		}
		view := f.e.CatalogRead()
		var routine *catalog.Procedure
		for _, descriptor := range view.Descriptors() {
			if p, ok := descriptor.(*catalog.Procedure); ok && p.Namespace() == f.schema && p.Name() == "usage_routine" {
				routine = p
				break
			}
		}
		if routine == nil || routine.SQL != nil || routine.SQLBody != nil || routine.SQLDefaults == nil ||
			routine.Host == nil || routine.RoutineDefinition() == nil || routine.RoutineDefinition() != routine.Host.Layout {
			t.Fatal("missing genuine host declaration with defaults")
		}
		in := input(view, dtpUnitAuthority(t, f, view))
		in.Context = t.Context()
		checkRows(t, in, fmt.Sprintf("usage_routine_%d", routine.Address().ObjectID), "a")
	})
}
