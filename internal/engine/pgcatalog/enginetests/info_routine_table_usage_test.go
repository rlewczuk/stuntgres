package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

type rtuUnitFixture struct {
	f       defaultUnitFixture
	state   *catalog.State
	a, b    *catalog.Relation
	routine *catalog.Procedure
}

func newRTUUnitFixture(t *testing.T) rtuUnitFixture {
	t.Helper()
	f := newDefaultUnitFixture(t)
	state := catalog.CloneState(f.e.Catalog.State)
	a := sequence.NewRelation(sequence.RelationSpec{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20300}, Namespace: f.schema, Name: "table_a", Revision: 1, Owner: f.owner, Columns: sequence.Columns(f.e.CatalogRead())})
	a.RelationKind = catalog.TableRelation
	b := *a
	b.ObjectAddress.ObjectID++
	b.ObjectName = "table_b"
	state.SetDescriptor(a.Address(), a)
	state.SetDescriptor(b.Address(), &b)
	routine := &catalog.Procedure{ObjectAddress: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 20311}, ObjectNamespace: f.schema, ObjectName: "routine", ObjectRevision: 1, Owner: f.reader, RoutineKind: catalog.FunctionRoutine, SQL: &proc.Definition{Standard: true}}
	u := rtuUnitFixture{f: f, state: state, a: a, b: &b, routine: routine}
	routine.SQLBody = u.program(a.Address(), b.Address())
	state.SetDescriptor(routine.Address(), routine)
	return u
}

func (u rtuUnitFixture) program(addresses ...ids.ObjectAddress) *stored.RoutineProgram {
	dependencies := make([]catalog.ExpressionDependency, len(addresses))
	for i, address := range addresses {
		dependencies[i] = catalog.ExpressionDependency{Ref: u.f.e.Catalog.Domain.Ref(u.state.Epoch(), address), Revision: 1}
	}
	return rtuUnitProgram(dependencies...)
}

func rtuUnitProgram(dependencies ...catalog.ExpressionDependency) *stored.RoutineProgram {
	return stored.NewRoutineProgram([]stored.RuleAction{stored.NewRuleAction(stored.RuleActionParts{
		Binding:      analyze.Binding{Dependencies: dependencies},
		Presentation: stored.NewView(stored.ViewParts{}),
	})})
}

func (u rtuUnitFixture) input(t *testing.T, state *catalog.State) pgcatalog.Input {
	t.Helper()
	return u.authorizedInput(t, dtpUnitAuthority(t, u.f, u.f.e.Catalog.Read(state)))
}

func (u rtuUnitFixture) authorizedInput(t *testing.T, auth core.AuthorizationView) pgcatalog.Input {
	t.Helper()
	view := auth.Catalog
	source := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: pgcatalog.InfoRoutineTableUsageOID})
	return pgcatalog.Input{Context: t.Context(), Catalog: view, Roles: auth.Roles, CatalogOwner: view.CatalogOwner(), Ref: view.CatalogOwner().Domain.Ref(view.Epoch(), source.Address()), Source: source, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: u.f.e, Auth: auth, Database: "captured_database"})}
}

func rtuUnitCheck(t *testing.T, in pgcatalog.Input, names ...string) [][]sqltype.Value {
	t.Helper()
	produce, ok := pgcatalog.ProducerFor(pgcatalog.InfoRoutineTableUsageOID)
	if !ok {
		t.Fatal("missing routine table usage producer")
	}
	captured, err := catalogrt.CaptureRows(in, produce)
	if err != nil {
		t.Fatal(err)
	}
	defer captured.Close()
	if captured.Ref != in.Ref || captured.View != nil || captured.Anonymous == nil {
		t.Fatal("invalid anonymous capture", captured)
	}
	got := map[string]int{}
	for _, row := range captured.Anonymous {
		if len(row) != 9 {
			t.Fatal("projection width", row)
		}
		for i, value := range row {
			column := in.Source.Columns[i]
			if value.Type() != column.Usage.Type || value.Type().ID() != 13248 || value.IsNull() || !value.ValidResult(column.Usage) || !column.Nullable || !column.NullabilityKnown || column.OriginTable != 16263 || column.OriginAttribute != int16(i+1) {
				t.Fatal("domain/provenance", i, value, column)
			}
		}
		for i, want := range []string{"captured_database", "default_schema", "routine_20311", "captured_database", "default_schema", "routine", "captured_database", "default_schema"} {
			if got := infoUserMappingsUnitText(t, row[i]); got != want {
				t.Fatalf("cell %d=%q want %q", i, got, want)
			}
		}
		got[infoUserMappingsUnitText(t, row[8])]++
	}
	want := map[string]int{}
	for _, name := range names {
		want[name]++
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("routine table pair bag", got, want)
	}
	return captured.Anonymous
}

func TestInfoRoutineTableUsageProducer(t *testing.T) {
	u := newRTUUnitFixture(t)
	rtuUnitCheck(t, u.input(t, u.state), "table_a", "table_b")
	attribute := u.a.Address()
	attribute.SubID = 1
	otherAttribute := attribute
	otherAttribute.SubID = 3
	tableoid := attribute
	tableoid.SubID = -6
	for _, refs := range [][]ids.ObjectAddress{{attribute}, {attribute, otherAttribute}, {u.a.Address(), attribute, otherAttribute, attribute, tableoid}, {tableoid}} {
		next := catalog.CloneState(u.state)
		routine := *u.routine
		routine.SQLBody = u.program(refs...)
		next.SetDescriptor(routine.Address(), &routine)
		rtuUnitCheck(t, u.input(t, next), "table_a")
	}
	// Aggregate execution-support captures are not logical caller edges. Operand
	// and ordinary definition captures remain direct table dependencies.
	for _, tc := range []struct {
		purposes []catalog.DependencyPurpose
		names    []string
	}{
		{[]catalog.DependencyPurpose{catalog.DefinitionDependency}, []string{"table_a"}},
		{[]catalog.DependencyPurpose{catalog.AggregateSupportDependency}, nil},
		{[]catalog.DependencyPurpose{catalog.OperandDependency}, []string{"table_a"}},
		{[]catalog.DependencyPurpose{catalog.AggregateSupportDependency, catalog.DefinitionDependency}, []string{"table_a"}},
	} {
		next := catalog.CloneState(u.state)
		routine := *u.routine
		ref := u.f.e.Catalog.Domain.Ref(next.Epoch(), u.a.Address())
		var dependencies []catalog.ExpressionDependency
		for _, purpose := range tc.purposes {
			dependencies = append(dependencies, catalog.ExpressionDependency{Ref: ref, Revision: 1, Purpose: purpose})
		}
		routine.SQLBody = rtuUnitProgram(dependencies...)
		next.SetDescriptor(routine.Address(), &routine)
		rtuUnitCheck(t, u.input(t, next), tc.names...)
	}
	// Stored replay-only and nonrelation edges cannot invent table pairs.
	next := catalog.CloneState(u.state)
	routine := *u.routine
	routine.SQLBody = u.program(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 20311}, ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 23})
	routine.DeclarationDependencies = []ids.ObjectAddress{u.a.Address()}
	next.SetDescriptor(routine.Address(), &routine)
	rtuUnitCheck(t, u.input(t, next))
	for _, kind := range []catalog.RoutineKind{catalog.FunctionRoutine, catalog.ProcedureRoutine, catalog.AggregateRoutine, catalog.WindowRoutine} {
		next := catalog.CloneState(u.state)
		routine := *u.routine
		routine.RoutineKind = kind
		next.SetDescriptor(routine.Address(), &routine)
		rtuUnitCheck(t, u.input(t, next), "table_a", "table_b")
	}
	for _, tc := range []struct {
		kind    catalog.RelationKind
		include bool
	}{
		{catalog.TableRelation, true}, {catalog.ViewRelation, true}, {catalog.ForeignRelation, true}, {catalog.PartitionedRelation, true},
		{catalog.SequenceRelation, false}, {catalog.MaterializedViewRelation, false}, {catalog.IndexRelation, false}, {catalog.CompositeRelation, false},
	} {
		next := catalog.CloneState(u.state)
		target := *u.a
		target.RelationKind = tc.kind
		if tc.kind == catalog.IndexRelation {
			target.SQLIndex = &catalog.IndexDefinition{}
		}
		next.SetDescriptor(target.Address(), &target)
		names := []string{"table_b"}
		if tc.include {
			names = append(names, "table_a")
		}
		rtuUnitCheck(t, u.input(t, next), names...)
	}
	// An index of a partitioned relation has ClassKind I, not i.
	next = catalog.CloneState(u.state)
	parent := *u.b
	parent.Partition = &catalog.PartitionDefinition{}
	next.SetDescriptor(parent.Address(), &parent)
	index := *u.a
	index.RelationKind = catalog.IndexRelation
	index.SQLIndex = &catalog.IndexDefinition{Parent: parent.Address()}
	next.SetDescriptor(index.Address(), &index)
	rtuUnitCheck(t, u.input(t, next), "table_b")
	// Pinning comes from actual catalog relation authority, not its namespace.
	next = catalog.CloneState(u.state)
	routine = *u.routine
	routine.SQLBody = u.program(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 1259})
	next.SetDescriptor(routine.Address(), &routine)
	rtuUnitCheck(t, u.input(t, next))
	virtual := *u.a
	virtual.RelationKind, virtual.VirtualView, virtual.CatalogView = catalog.CatalogRelation, true, true
	next.SetDescriptor(virtual.Address(), &virtual)
	routine.SQLBody = u.program(virtual.Address())
	next.SetDescriptor(routine.Address(), &routine)
	rtuUnitCheck(t, u.input(t, next), "table_a")
	empty := catalog.CloneState(u.f.e.Catalog.State)
	rtuUnitCheck(t, u.input(t, empty))
}

func TestInfoRoutineTableUsageDefaults(t *testing.T) {
	u := newRTUUnitFixture(t)
	view := u.f.e.Catalog.Read(u.state)
	regclass, _ := view.LookupType(sqltype.Regclass)
	defaults := func(address *ids.ObjectAddress) *stored.RoutineDefaults {
		t.Helper()
		value := sqltype.Null(regclass)
		info := expr.Info{Usage: regclass.Usage()}
		if address != nil {
			info.RegclassRef = view.CatalogOwner().Domain.Ref(view.Epoch(), *address)
			value = sqltype.String(regclass, strconv.FormatUint(uint64(address.ObjectID), 10))
		}
		payload, err := stored.NewRoutineDefaults(t.Context(), view, nil, []expr.Expr{plan.LiteralExpr{Info: info, Value: value}})
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}
	address := u.b.Address()
	for _, tc := range []struct {
		name   string
		body   bool
		target *ids.ObjectAddress
		want   []string
	}{
		{"default-only", false, &address, []string{"table_b"}},
		{"body-default-union", true, &address, []string{"table_a", "table_b"}},
		{"null-default", false, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := catalog.CloneState(u.state)
			routine := *u.routine
			routine.SQL = &proc.Definition{} // Quoted/PL-style declaration, no SQLBody gate.
			routine.SQLBody = nil
			if tc.body {
				routine.SQLBody = u.program(u.a.Address(), u.b.Address())
			}
			routine.SQLDefaults = defaults(tc.target)
			next.SetDescriptor(routine.Address(), &routine)
			rtuUnitCheck(t, u.input(t, next), tc.want...)
		})
	}
}

func TestInfoRoutineTableUsageCapture(t *testing.T) {
	u := newRTUUnitFixture(t)
	auth := dtpUnitAuthority(t, u.f, u.f.e.Catalog.Read(u.state))
	in := u.authorizedInput(t, auth)
	produce, _ := pgcatalog.ProducerFor(pgcatalog.InfoRoutineTableUsageOID)
	as := func(a core.AuthorizationView, actor authorization.PrincipalRef) pgcatalog.Input {
		a.State.CurrentUser = actor
		return u.authorizedInput(t, a)
	}
	for _, actor := range []authorization.PrincipalRef{auth.State.CurrentUser, u.f.owner, u.f.member} {
		rtuUnitCheck(t, as(auth, actor), "table_a", "table_b")
	}
	rtuUnitCheck(t, as(auth, u.f.reader)) // Source ownership is not target ownership.
	granted := catalog.CloneState(u.state)
	allowed := *u.a
	allowed.Security.ACL = authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{defaultUnitReaderEntry(u.f, authorization.SelectPrivilege, 0)}}
	granted.SetDescriptor(allowed.Address(), &allowed)
	rtuUnitCheck(t, as(dtpUnitAuthority(t, u.f, u.f.e.Catalog.Read(granted)), u.f.reader))
	retained := rtuUnitCheck(t, in, "table_a", "table_b")
	changed := catalog.CloneState(u.state)
	renamed := *u.a
	renamed.ObjectName, renamed.Owner = "renamed_a", u.f.reader
	changed.SetDescriptor(renamed.Address(), &renamed)
	changedAuth := dtpUnitAuthority(t, u.f, u.f.e.Catalog.Read(changed))
	rtuUnitCheck(t, as(changedAuth, u.f.owner), "table_b")
	rtuUnitCheck(t, as(changedAuth, u.f.reader), "renamed_a")
	rtuUnitCheck(t, in, "table_a", "table_b")
	old := map[string]int{}
	for _, row := range retained {
		old[infoUserMappingsUnitText(t, row[8])]++
	}
	if !reflect.DeepEqual(old, map[string]int{"table_a": 1, "table_b": 1}) {
		t.Fatal("retained capture changed", old)
	}
	role, _ := auth.Roles.Find(u.f.owner)
	role.Name = "new_owner_name"
	root, err := auth.RoleRecord.Root.PutDescriptor(role)
	if err != nil {
		t.Fatal(err)
	}
	paired := auth
	paired.RoleRecord = &access.RoleRecord{Root: root, Revision: paired.RoleRecord.Revision + 1}
	paired.Recapture(in.Catalog)
	rtuUnitCheck(t, u.authorizedInput(t, paired), "table_a", "table_b")
	for _, mutate := range []func(*pgcatalog.Input){
		func(in *pgcatalog.Input) { in.CatalogOwner = &engine.New().Catalog.Owner },
		func(in *pgcatalog.Input) { in.Catalog = engine.New().CatalogRead() },
		func(in *pgcatalog.Input) { in.Roles = paired.Roles },
		func(in *pgcatalog.Input) { in.Ref.Epoch++ },
		func(in *pgcatalog.Input) { in.Ref.Epoch = 0 },
		func(in *pgcatalog.Input) { in.Ref = new(ids.Domain).Ref(in.Catalog.Epoch(), in.Source.Address()) },
		func(in *pgcatalog.Input) { source := *in.Source; in.Source = &source },
		func(in *pgcatalog.Input) {
			a := auth
			a.RoleRecord = nil
			in.Runtime = core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: u.f.e, Auth: a})
		},
		func(in *pgcatalog.Input) { in.Runtime = nil },
	} {
		next := in
		mutate(&next)
		if rows, err := produce(next); rows != nil || err == nil {
			t.Fatal("invalid capture accepted", rows, err)
		}
	}
	for _, remaining := range []int{1, 6, 10} {
		next := in
		next.Context = &dtpCancelContext{Context: context.Background(), remaining: remaining}
		if rows, err := produce(next); rows != nil || !errors.Is(err, context.Canceled) {
			t.Fatal("cancellation exposed prefix", rows, err)
		}
	}
}

func TestInfoRoutineTableUsageMalformed(t *testing.T) {
	u := newRTUUnitFixture(t)
	produce, _ := pgcatalog.ProducerFor(pgcatalog.InfoRoutineTableUsageOID)
	for _, malformed := range []string{"width", "attributes", "domain", "foreign-domain", "missing", "namespace", "routine-namespace", "invalid-after-valid", "invalid-pinned-attribute", "view-tableoid", "unavailable-definition"} {
		t.Run(malformed, func(t *testing.T) {
			next := catalog.CloneState(u.state)
			in := u.input(t, next)
			switch malformed {
			case "width", "attributes", "domain", "foreign-domain":
				source := *in.Source
				source.Columns = append([]catalog.Column(nil), source.Columns...)
				switch malformed {
				case "width":
					source.Columns = source.Columns[:8]
				case "attributes":
					source.Attributes = source.Attributes[:8]
				case "domain":
					source.Columns[0].Usage.Type, _ = in.Catalog.LookupType(sqltype.Name)
				case "foreign-domain":
					source.Columns[0].Usage.Type, _ = engine.New().CatalogRead().LookupType(13248)
				}
				next.SetDescriptor(source.Address(), &source)
			case "view-tableoid":
				target := *u.a
				target.RelationKind = catalog.ViewRelation
				next.SetDescriptor(target.Address(), &target)
				routine := *u.routine
				address := target.Address()
				address.SubID = -6
				routine.SQLBody = u.program(target.Address(), address)
				next.SetDescriptor(routine.Address(), &routine)
			case "namespace":
				target := *u.a
				target.ObjectNamespace.ObjectID = 999999
				next.SetDescriptor(target.Address(), &target)
			case "routine-namespace":
				routine := *u.routine
				routine.ObjectNamespace.ObjectID = 999999
				next.SetDescriptor(routine.Address(), &routine)
			case "unavailable-definition":
				routine := *u.routine
				action := u.program(u.a.Address()).Action(0)
				routine.SQLBody = stored.NewRoutineProgram([]stored.RuleAction{action.With(func(parts *stored.RuleActionParts) {
					parts.Presentation = nil
				})})
				next.SetDescriptor(routine.Address(), &routine)
			default:
				routine := *u.routine
				address := u.a.Address()
				if malformed == "missing" {
					address.ObjectID = 999999
				} else {
					address.SubID = 99
				}
				if malformed == "invalid-pinned-attribute" {
					address.ObjectID = 1259
				}
				routine.SQLBody = u.program(u.a.Address(), address)
				next.SetDescriptor(routine.Address(), &routine)
			}
			if rows, err := produce(u.input(t, next)); rows != nil || err == nil {
				t.Fatal("malformed metadata accepted", malformed, rows, err)
			}
		})
	}
}
