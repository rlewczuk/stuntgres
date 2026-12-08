package schemacmds_test

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const cubeGiSTMethod = 783
const cubeGiSTClassName = "gist_cube_ops"

func cubeGiSTClassFacts(t *testing.T, view catalog.Read, ext *catalog.Extension, base *catalog.Type) (*catalog.OperatorClass, *catalog.OperatorFamily, sqltype.IndexClass) {
	t.Helper()
	class, ok := view.LookupOperatorClass(ext.TargetNamespace, cubeGiSTMethod, cubeGiSTClassName)
	if !ok {
		t.Fatal("missing installed cube GiST class")
	}
	family, ok := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	if !ok {
		t.Fatal("missing installed cube GiST family")
	}
	if class.Namespace() != ext.TargetNamespace || class.Method != cubeGiSTMethod || !class.Default || class.InputType != base.Address().ObjectID || class.StorageType != 0 ||
		family.Name() != cubeGiSTClassName || family.Namespace() != ext.TargetNamespace || family.Method != cubeGiSTMethod {
		t.Fatal("wrong released class or family", class, family)
	}
	selected, ok, err := view.DefaultIndexClass(cubeGiSTMethod, base.SQLType)
	if err != nil || !ok || !selected.IsGiST() || selected.OID() != uint32(class.Address().ObjectID) || selected.FamilyOID() != uint32(family.Address().ObjectID) {
		t.Fatal("wrong cube GiST default", selected, err)
	}
	return class, family, selected
}

func TestCubeGiSTProviderIdentity(t *testing.T) {
	e, ext, base := cubeUnitInstalled(t)
	view := e.CatalogRead()
	class, family, selected := cubeGiSTClassFacts(t, view, ext, base)
	if err := extension.StockCube.ValidateExtension(view, ext); err != nil {
		t.Fatal(err)
	}
	if bound, err := routine.BindClassSupport(view, selected); err != nil || !bound.SameIdentity(selected) {
		t.Fatal("installed GiST class did not bind", bound, err)
	}
	if _, ok := view.LookupOperatorClass(ext.TargetNamespace, cubeGiSTMethod, "cube_ops"); ok {
		t.Fatal("cube_ops is not a GiST alias")
	}
	btree, ok, err := view.DefaultIndexClass(403, base.SQLType)
	if err != nil || !ok || btree.Name != "cube_ops" || btree.FamilyOID() == selected.FamilyOID() {
		t.Fatal("cube B-tree default lost its own class and family", btree, err)
	}
	if _, err := routine.BindIndexOrdering(view, base.SQLType.Usage(), btree); err != nil {
		t.Fatal("cube B-tree support was replaced", err)
	}

	cube := base.Address().ObjectID
	wantEdges := map[pgcatalog.DependEdge]int{}
	addEdge := func(from, to ids.ObjectAddress, kind byte) {
		wantEdges[pgcatalog.DependEdge{Dependent: from, Referenced: to, DepType: kind}]++
	}
	familyRows := make(map[ids.ObjectAddress]bool)
	for _, d := range []catalog.Descriptor{class, family} {
		origin := catalog.DescriptorOrigin(d)
		if !origin.Valid(d.Address()) || origin.Installation != ext.Installation || catalog.ExtensionMembership(d) != ext.Address() || !slices.Contains(ext.Members, d.Address()) {
			t.Fatal("class/family did not come from a sealed cube declaration", d)
		}
		addEdge(d.Address(), ext.Address(), 'e')
		owner, err := extension.OwnerIdentity(view, d)
		if err != nil || owner.Name != cubeGiSTClassName || owner.Schema != "public" || owner.Signature != "gist" {
			t.Fatal("class/family lost its method-qualified owner identity", owner, err)
		}
	}

	binder := enginetest.ExpressionBinder(t, t.Context(), e, sqltype.InputEnvironment{}, nil)
	cubeLiteral := func(text string) expr.Expr {
		v, err := base.SQLType.Input(t.Context(), text, -1)
		if err != nil {
			t.Fatal(err)
		}
		return binder.Literal(v, parser.Position{})
	}
	left, near, far := cubeLiteral("(3,1),(1,4)"), cubeLiteral("(3,4)"), cubeLiteral("(6,8)")
	int4, _ := view.LookupType(sqltype.Int4)
	coordinate, err := sqltype.Integer(int4, -4)
	if err != nil {
		t.Fatal(err)
	}
	eval := &exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context(), Catalog: view}}
	for _, spec := range []struct {
		strategy       int16
		operator, proc string
		right, result  ids.OID
		purpose        byte
		sort           ids.OID
		arg            expr.Expr
		want           any
	}{
		{3, "&&", "cube_overlap", cube, 16, 's', 0, near, true},
		{6, "=", "cube_eq", cube, 16, 's', 0, near, false},
		{7, "@>", "cube_contains", cube, 16, 's', 0, near, true},
		{8, "<@", "cube_contained", cube, 16, 's', 0, near, false},
		{15, "~>", "cube_coord_llur", 23, 701, 'o', 1970, binder.Literal(coordinate, parser.Position{}), float64(-4)},
		{16, "<#>", "distance_taxicab", cube, 701, 'o', 1970, far, float64(7)},
		{17, "<->", "cube_distance", cube, 701, 'o', 1970, far, float64(5)},
		{18, "<=>", "distance_chebyshev", cube, 701, 'o', 1970, far, float64(4)},
	} {
		t.Run(spec.operator, func(t *testing.T) {
			row, ok := view.FamilyOperator(class.Family, cube, spec.right, spec.strategy, spec.purpose)
			if !ok || row.Method != cubeGiSTMethod || row.SortFamily != spec.sort || row.InternalOwner != (ids.ObjectAddress{}) {
				t.Fatal("wrong loose operator row", row)
			}
			sig := fmt.Sprintf("%d,%d", cube, spec.right)
			operator := view.MustOperator(view.NameAddress(ids.NameKey{ClassID: ids.OperatorClassID, Namespace: ext.TargetNamespace, Name: spec.operator, Signature: sig}))
			proc := view.MustProcedure(view.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: ext.TargetNamespace, Name: spec.proc, Signature: sig}))
			if row.Operator != operator.Address().ObjectID || operator.Function != proc.Address().ObjectID || operator.Result != spec.result || proc.Result != spec.result || !catalog.SameInstallation(operator, ext.Installation) || !catalog.SameInstallation(proc, ext.Installation) {
				t.Fatal("strategy does not reuse the installed scalar declaration", row, operator, proc)
			}
			if err := (routine.OperatorProvider{}).Validate(view, operator); err != nil {
				t.Fatal(err)
			}
			familyRows[row.Address()] = true
			addEdge(row.Address(), family.Address(), 'a')
			addEdge(row.Address(), operator.Address(), 'a')

			// Evaluate the existing boxed SQL provider, not the metadata callback.
			node, err := binder.BindSelectedOperatorRoutine(proc, []expr.Expr{left, spec.arg}, parser.Position{})
			if err != nil {
				t.Fatal(err)
			}
			selected, err := routine.ExpressionRoutineDescriptor(node)
			resultType, _ := view.LookupType(sqltype.ID(spec.result))
			if err != nil || selected != proc || node.ResultUsage().Type != resultType {
				t.Fatal("scalar binding lost its exact installed procedure or result type", selected, node, err)
			}
			value, err := node.Eval(eval)
			if err != nil || value.Type() != resultType || value.IsNull() {
				t.Fatal("typed scalar result", value, err)
			}
			switch want := spec.want.(type) {
			case bool:
				if got, err := value.Boolean(); err != nil || got != want {
					t.Fatalf("%s = %t, want %t: %v", spec.operator, got, want, err)
				}
			case float64:
				if got, err := value.Float(); err != nil || got != want {
					t.Fatalf("%s = %g, want %g: %v", spec.operator, got, want, err)
				}
			}
		})
	}

	// Use the existing remapper over a shared recipe; no numeric source OIDs
	// may survive in a dynamic formal, result, or owning member's reference.
	mapping := make(map[ids.ObjectAddress]ids.ObjectAddress)
	markForRemint := func(address ids.ObjectAddress) {
		mapping[address] = ids.ObjectAddress{ClassID: address.ClassID, ObjectID: enginetest.CatalogUnitOID(t, e)}
	}
	for _, address := range []ids.ObjectAddress{base.Address(), ext.Address(), class.Address(), family.Address()} {
		markForRemint(address)
	}
	type supportProof struct {
		row  *catalog.OperatorFamilySupport
		proc *catalog.Procedure
	}
	var supports []supportProof
	newCube := mapping[base.Address()].ObjectID
	for _, spec := range []struct {
		number        int16
		name, formals string
		portable      string
		result        ids.OID
		needsTypeEdge bool
	}{
		{1, "g_cube_consistent", "2281,cube,21,26,2281", "pg_catalog.internal, public.cube, smallint, pg_catalog.oid, pg_catalog.internal", 16, false},
		{2, "g_cube_union", "2281,2281", "pg_catalog.internal, pg_catalog.internal", 0, true},
		{5, "g_cube_penalty", "2281,2281,2281", "pg_catalog.internal, pg_catalog.internal, pg_catalog.internal", 2281, true},
		{6, "g_cube_picksplit", "2281,2281", "pg_catalog.internal, pg_catalog.internal", 2281, true},
		{7, "g_cube_same", "cube,cube,2281", "public.cube, public.cube, pg_catalog.internal", 2281, false},
		{8, "g_cube_distance", "2281,cube,21,26,2281", "pg_catalog.internal, public.cube, smallint, pg_catalog.oid, pg_catalog.internal", 701, false},
	} {
		sig := strings.ReplaceAll(spec.formals, "cube", fmt.Sprint(cube))
		proc := view.MustProcedure(view.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: ext.TargetNamespace, Name: spec.name, Signature: sig}))
		row, ok := view.FamilySupport(class.Family, cube, cube, spec.number)
		owner, flavor := class.Address(), byte('n')
		if spec.number == 8 {
			owner, flavor = ids.ObjectAddress{}, 'a'
		}
		if !ok || row.InternalOwner != owner || row.Function != proc.Address().ObjectID || !row.CatalogVisible {
			t.Fatalf("wrong support %d member: %v", spec.number, row)
		}
		result := spec.result
		if result == 0 {
			result = cube
		}
		if proc.Signature != catalog.ProcedureSignature(sig) || proc.Result != result || !proc.Strict || proc.Volatility != expr.Immutable || proc.Installed.Parallel != 's' || proc.Installed.ReturnsSet || proc.RoutineKind != catalog.FunctionRoutine ||
			proc.Display.Language != catalog.CRoutineLanguage || proc.Display.Source != spec.name || !proc.Display.HasBinary || proc.Display.Binary != "$libdir/cube" || proc.HostHandler != nil || proc.SQL != nil || proc.SQLBody != nil ||
			proc.Extension != ext.Address() || proc.Owner != ext.Owner || !catalog.SameInstallation(proc, ext.Installation) || !slices.Contains(ext.Members, proc.Address()) {
			t.Fatalf("wrong support %d declaration: %v", spec.number, proc)
		}
		if symbol, err := extension.ProcedureSymbol(view, proc); err != nil || symbol != spec.name {
			t.Fatal("support declaration has no authentic C symbol", symbol, err)
		}
		identity, err := extension.OwnerIdentity(view, proc)
		if err != nil || identity.Kind != "procedure" || identity.Name != spec.name || identity.Schema != "public" || identity.Signature != spec.portable {
			t.Fatal("support lost its portable owner identity", identity, err)
		}
		familyRows[row.Address()] = true
		addEdge(row.Address(), proc.Address(), flavor)
		addEdge(proc.Address(), ext.Address(), 'e')
		if owner != (ids.ObjectAddress{}) {
			addEdge(row.Address(), owner, 'i')
		} else {
			addEdge(row.Address(), family.Address(), 'a')
		}
		if spec.needsTypeEdge {
			addEdge(row.Address(), base.Address(), 'n')
		}
		supports = append(supports, supportProof{row: row, proc: proc})
		markForRemint(proc.Address())
		markForRemint(row.Address())
	}
	for address, d := range view.Descriptors() {
		switch row := d.(type) {
		case *catalog.OperatorFamilyOperator:
			if row.Family != class.Family {
				continue
			}
		case *catalog.OperatorFamilySupport:
			if row.Family != class.Family {
				continue
			}
		default:
			continue
		}
		if !familyRows[address] || slices.Contains(ext.Members, address) || slices.Contains(ext.Installation.Members, address) {
			t.Fatal("unexpected strategy/support or extension ownership of a family row", d)
		}
	}
	edges, err := pgcatalog.CollectDepend(t.Context(), view, core.NewCatalogRuntime(core.CatalogRuntimeFields{}))
	if err != nil {
		t.Fatal(err)
	}
	gotEdges := map[pgcatalog.DependEdge]int{}
	for _, edge := range edges {
		if familyRows[edge.Dependent] || wantEdges[edge] != 0 {
			gotEdges[edge]++
		}
	}
	if !maps.Equal(gotEdges, wantEdges) {
		t.Fatalf("cube GiST dependency bag: got %v, want %v", gotEdges, wantEdges)
	}

	remap := extension.DescriptorRemapper(t.Context(), mapping)
	mappedClass := enginetest.Must(remap(class)).(*catalog.OperatorClass)
	mappedExt := enginetest.Must(remap(ext)).(*catalog.Extension)
	if mappedClass.Address() != mapping[class.Address()] || mappedClass.InputType != newCube || mappedClass.Family != mapping[family.Address()].ObjectID || mappedClass.Extension != mappedExt.Address() ||
		!mappedClass.Origin.Valid(mappedClass.Address()) || mappedClass.Origin.Installation != mappedExt.Installation || mappedClass.Origin.Installation == class.Origin.Installation {
		t.Fatal("reminted class does not own a separate installation graph", mappedClass)
	}
	for _, proof := range supports {
		p := enginetest.Must(remap(proof.proc)).(*catalog.Procedure)
		row := enginetest.Must(remap(proof.row)).(*catalog.OperatorFamilySupport)
		owner := ids.ObjectAddress{}
		if proof.row.Number != 8 {
			owner = mappedClass.Address()
		}
		result := proof.proc.Result
		if result == cube {
			result = newCube
		}
		formals := strings.Split(string(proof.proc.Signature), ",")
		for i, formal := range formals {
			if formal == fmt.Sprint(cube) {
				formals[i] = fmt.Sprint(newCube)
			}
		}
		if p.Address() != mapping[proof.proc.Address()] || p.Extension != mappedExt.Address() || p.Result != result || p.Signature != catalog.ProcedureSignature(strings.Join(formals, ",")) ||
			!p.Origin.Valid(p.Address()) || p.Origin.Installation != mappedExt.Installation || p.Origin.Declaration != proof.proc.Origin.Declaration ||
			row.Address() != mapping[proof.row.Address()] || row.Function != p.Address().ObjectID || row.Family != mappedClass.Family || row.Left != newCube || row.Right != newCube || row.InternalOwner != owner {
			t.Fatal("reminted support retained a source identity", p, row)
		}
		canonical := mappedExt.Installation.Declarations[p.Origin.Declaration].(*catalog.Procedure)
		if canonical.Signature != p.Signature || canonical.Result != p.Result || canonical.Address() != p.Address() {
			t.Fatal("reminted released declaration disagrees with live procedure", canonical, p)
		}
		if current, _ := view.FamilySupport(class.Family, cube, cube, proof.row.Number); current != proof.row || view.Get(proof.proc.Address()) != proof.proc {
			t.Fatal("remint changed the captured source graph", proof)
		}
	}
}

func TestCubeGiSTProviderConflicts(t *testing.T) {
	t.Run("atomic_class_collision", cubeGiSTAtomicClassCollision)
	e, ext, base := cubeUnitInstalled(t)
	captured := e.CatalogRead()
	class, family, selected := cubeGiSTClassFacts(t, captured, ext, base)
	cube := base.Address().ObjectID
	mustSupport := func(number int16) *catalog.OperatorFamilySupport {
		t.Helper()
		row, ok := captured.FamilySupport(class.Family, cube, cube, number)
		if !ok {
			t.Fatalf("missing installed support %d", number)
		}
		return row
	}
	one, eight := mustSupport(1), mustSupport(8)
	proc := captured.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: one.Function})
	for _, number := range []int16{1, 2, 5, 6, 7} {
		t.Run(fmt.Sprintf("missing_required_row_%d", number), func(t *testing.T) {
			state := catalog.CloneState(captured.State())
			state.RemoveDescriptor(mustSupport(number).Address())
			if _, err := routine.BindClassSupport(captured.WithState(state), selected); err == nil {
				t.Fatal("class binder accepted a missing INTERNAL support")
			}
		})
	}
	for _, tc := range []struct {
		name string
		edit func(*catalog.State)
	}{
		{"missing_required_procedure", func(s *catalog.State) { s.RemoveDescriptor(proc.Address()) }},
		{"required_row_made_loose", func(s *catalog.State) {
			n := *one
			n.InternalOwner = ids.ObjectAddress{}
			s.SetDescriptor(n.Address(), &n)
		}},
		{"required_row_owned_by_family", func(s *catalog.State) {
			n := *one
			n.InternalOwner = family.Address()
			s.SetDescriptor(n.Address(), &n)
		}},
		{"authentic_callback_in_wrong_role", func(s *catalog.State) {
			n := *one
			n.Function = eight.Function // The authentic distance procedure has the same formals.
			s.SetDescriptor(n.Address(), &n)
		}},
		{"changed_required_formals", func(s *catalog.State) {
			n := *proc
			n.Signature = "2281,23,21,26,2281"
			s.UnbindName(catalog.DescriptorNameKey(proc))
			s.SetDescriptor(n.Address(), &n)
			s.BindName(catalog.DescriptorNameKey(&n), n.Address())
		}},
		{"class_lost_origin", func(s *catalog.State) {
			n := *class
			n.Origin = nil
			s.SetDescriptor(n.Address(), &n)
		}},
		{"family_lost_origin", func(s *catalog.State) {
			n := *family
			n.Origin = nil
			s.SetDescriptor(n.Address(), &n)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := catalog.CloneState(captured.State())
			tc.edit(state)
			if _, err := routine.BindClassSupport(captured.WithState(state), selected); err == nil {
				t.Fatal("damaged installed graph was admitted by the class binder")
			}
		})
	}

	t.Run("same_name_replacement_procedure", func(t *testing.T) {
		state := catalog.CloneState(captured.State())
		state.RemoveDescriptor(proc.Address())
		replacement := *proc
		replacement.ObjectAddress.ObjectID = enginetest.CatalogUnitOID(t, e)
		replacement.Origin, replacement.Extension, replacement.Implementation = nil, ids.ObjectAddress{}, nil
		state.SetDescriptor(replacement.Address(), &replacement)
		state.BindName(catalog.DescriptorNameKey(&replacement), replacement.Address())
		member := *one
		member.Function = replacement.Address().ObjectID
		state.SetDescriptor(member.Address(), &member)
		if _, err := routine.BindClassSupport(captured.WithState(state), selected); err == nil {
			t.Fatal("a same-name and same-signature procedure gained the required support role")
		}
	})
	t.Run("foreign_installed_class", func(t *testing.T) {
		other, otherExt, otherBase := cubeUnitInstalled(t)
		foreign, _, _ := cubeGiSTClassFacts(t, other.CatalogRead(), otherExt, otherBase)
		if foreign.Address() != class.Address() || foreign.Family != class.Family || foreign.InputType != class.InputType || foreign.Origin.Installation == class.Origin.Installation {
			t.Fatal("fixture did not create a separate installation with matching numeric roles")
		}
		state := catalog.CloneState(captured.State())
		// Use an actual foreign installation, keeping the local physical identity
		// unchanged so the comparison of method/input/family cannot reject it first.
		replacement := *class
		replacement.Origin = foreign.Origin
		state.SetDescriptor(class.Address(), &replacement)
		if _, err := routine.BindClassSupport(captured.WithState(state), selected); err == nil {
			t.Fatal("foreign installation origin granted cube GiST authority")
		}
	})
	t.Run("same_name_replacement_class", func(t *testing.T) {
		state := catalog.CloneState(captured.State())
		state.RemoveDescriptor(class.Address())
		replacement := *class
		replacement.ObjectAddress.ObjectID = enginetest.CatalogUnitOID(t, e)
		replacement.Origin, replacement.Extension = nil, ids.ObjectAddress{}
		state.SetDescriptor(replacement.Address(), &replacement)
		state.BindName(catalog.DescriptorNameKey(&replacement), replacement.Address())
		current := captured.WithState(state)
		fresh, ok := current.IndexClass(replacement.Address().ObjectID)
		if !ok || fresh.Name != selected.Name || fresh.OID() == selected.OID() {
			t.Fatal("missing fresh class capture for the actual same-name replacement", fresh)
		}
		if _, err := routine.BindClassSupport(current, selected); err == nil {
			t.Fatal("an old class capture was rebound by name to the replacement")
		}
	})
	t.Run("published_presentation_and_loose_members", func(t *testing.T) {
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		const nextOwner = "cube_gist_owner"
		if _, err := e.Execute(op, &parser.CreateRole{Name: parser.Identifier{Text: nextOwner}, DefaultLogin: true}, 0, nil); err != nil {
			t.Fatal(err)
		}
		owner, err := e.ResolveLogin(nextOwner)
		if err != nil {
			t.Fatal(err)
		}
		stage := e.BeginCatalogStage(e.CatalogRead())
		defer e.DiscardCatalogStage(stage)
		renamed := *class
		renamed.ObjectName, renamed.Owner = "renamed_gist_cube_ops", owner
		renamed.ObjectRevision++
		renamedProc := *proc
		renamedProc.ObjectName = "renamed_consistent"
		renamedProc.ObjectRevision++
		for _, d := range []catalog.Descriptor{&renamed, &renamedProc} {
			if err := stage.Replace(d); err != nil {
				t.Fatal(err)
			}
		}
		looseOp, ok := captured.FamilyOperator(class.Family, cube, cube, 17, 'o')
		if !ok {
			t.Fatal("missing original loose distance operator")
		}
		for _, d := range []catalog.Descriptor{eight, looseOp} {
			ref := stage.Base.Domain().Ref(stage.Base.Epoch(), d.Address())
			if err := stage.Remove(ref); err != nil {
				t.Fatal(err)
			}
		}
		extensionUnitPublish(t, e, op, stage)
		current := e.CatalogRead()
		bound, err := routine.BindClassSupport(current, selected)
		if err != nil || bound.Name != renamed.Name() || !bound.SameIdentity(selected) {
			t.Fatal("lawful presentation or loose-member changes invalidated required authority", bound, err)
		}
		if live, ok := current.OperatorClass(class.Address().ObjectID); !ok || live.Owner != renamed.Owner || live.Origin != class.Origin || current.Get(eight.Address()) != nil || current.Get(looseOp.Address()) != nil {
			t.Fatal("presentation or loose-member changes were not published", live)
		}
		if symbol, err := extension.ProcedureSymbol(current, current.MustProcedure(proc.Address())); err != nil || symbol != "g_cube_consistent" {
			t.Fatal("renaming the genuine procedure changed its released role", symbol, err)
		}
		old, err := routine.BindClassSupport(captured, selected)
		if err != nil || old.Name != class.Name() || captured.Get(class.Address()) != class || captured.Get(proc.Address()) != proc || captured.Get(eight.Address()) != eight || captured.Get(looseOp.Address()) != looseOp {
			t.Fatal("binding from a retained view did not retain its original graph", old, err)
		}
	})
}

func cubeGiSTAtomicClassCollision(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	point, ok := e.CatalogRead().DefaultOperatorClass(cubeGiSTMethod, ids.OID(sqltype.Point))
	if !ok {
		t.Fatal("missing bootstrap GiST point class")
	}
	incumbent := &catalog.OperatorClass{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: enginetest.CatalogUnitOID(t, e)},
		ObjectNamespace: namespace,
		ObjectRevision:  1,
		ObjectName:      cubeGiSTClassName,
		Method:          cubeGiSTMethod,
		Family:          point.Family,
		InputType:       point.InputType,
		Owner:           op.RoleState().CurrentUser,
	}
	before := enginetest.AccessMethodPublish(t, e, incumbent)
	creation := &parser.CreateExtension{Name: parser.Identifier{Text: "cube"}, Options: []parser.ExtensionOption{{Name: "schema", Value: parser.Identifier{Text: "public"}}}}
	e.Mu.Lock()
	failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, creation)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(failed)
	classKey := catalog.DescriptorNameKey(incumbent)
	var diagnostic *sqlstate.Error
	if failed == nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42710" || failed.LookupName(classKey) != incumbent.Address() {
		t.Fatal("stock installation did not reach the real class conflict", err)
	}
	keys := []ids.NameKey{
		{ClassID: ids.ExtensionClassID, Name: "cube"},
		{ClassID: ids.TypeClassID, Namespace: namespace, Name: "cube"},
		{ClassID: ids.ProcedureClassID, Namespace: namespace, Name: "cube_in", Signature: "2275"},
		{ClassID: ids.ProcedureClassID, Namespace: namespace, Name: "g_cube_penalty", Signature: "2281,2281,2281"},
		catalog.FamilyNameKey(namespace, cubeGiSTMethod, cubeGiSTClassName),
	}
	var stagedAddresses []ids.ObjectAddress
	for _, key := range keys {
		address := failed.LookupName(key)
		if address == (ids.ObjectAddress{}) {
			t.Fatal("fixture did not reach a late conflict after staging the scalar prefix", key)
		}
		stagedAddresses = append(stagedAddresses, address)
	}
	extensionUnitDiscardFailed(t, e, failed)
	after := e.CatalogRead()
	if after.State() != before.State() || after.Get(incumbent.Address()) != incumbent || after.NameAddress(catalog.DescriptorNameKey(incumbent)) != incumbent.Address() {
		t.Fatal("failed installation changed the committed catalog or incumbent class")
	}
	for i, key := range keys {
		if after.NameAddress(key) != (ids.ObjectAddress{}) || after.Get(stagedAddresses[i]) != nil {
			t.Fatal("failed class collision leaked a staged prefix", key)
		}
	}
}
