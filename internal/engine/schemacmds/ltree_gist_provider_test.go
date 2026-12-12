package schemacmds_test

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

// Released scalar recipe positions, independent of the provider's constants.
const (
	ltreeGiSTMethod      ids.OID = 783
	ltreeGiSTClassName           = "gist_ltree_ops"
	ltreeGiSTStorageSlot         = 94
	ltreeGiSTArraySlot           = 97
	ltreeGiSTOptionsSlot         = 105
	ltreeGiSTFamilySlot          = 106
	ltreeGiSTClassSlot           = 107
	ltreeGiSTEnd                 = 117
)

var ltreeGiSTExtensionName = ids.NameKey{ClassID: ids.ExtensionClassID, Name: "ltree"}

func ltreeGiSTClassFacts(t *testing.T, view catalog.Read, ext *catalog.Extension, path *catalog.Type) (*catalog.OperatorClass, *catalog.OperatorFamily, sqltype.IndexClass) {
	t.Helper()
	class, ok := view.LookupOperatorClass(ext.TargetNamespace, ltreeGiSTMethod, ltreeGiSTClassName)
	if !ok || len(ext.Installation.Members) != ltreeGiSTEnd || class.Address() != ext.Installation.Members[ltreeGiSTClassSlot] {
		t.Fatal("missing released scalar GiST class role", class)
	}
	family, ok := view.OperatorFamily(ext.Installation.Members[ltreeGiSTFamilySlot])
	if !ok || family.Address().ObjectID != class.Family || family.Name() != ltreeGiSTClassName || family.Namespace() != ext.TargetNamespace || family.Method != ltreeGiSTMethod ||
		class.Namespace() != ext.TargetNamespace || class.Method != ltreeGiSTMethod || !class.Default || class.InputType != path.Address().ObjectID || class.StorageType != ext.Installation.Members[ltreeGiSTStorageSlot].ObjectID {
		t.Fatal("incorrect released scalar GiST family or class", family, class)
	}
	selected, ok, err := view.DefaultIndexClass(ltreeGiSTMethod, path.SQLType)
	if err != nil || !ok || !selected.IsGiST() || selected.OID() != uint32(class.Address().ObjectID) || selected.FamilyOID() != uint32(class.Family) || selected.InputOID() != uint32(class.InputType) || selected.StorageOID() != uint32(class.StorageType) {
		t.Fatal("default GiST selection lost input or storage identity", selected, err)
	}
	return class, family, selected
}

func TestLtreeGiSTProviderIdentity(t *testing.T) {
	e, ext, path := ltreeUnitInstalled(t)
	view := e.CatalogRead()
	class, family, selected := ltreeGiSTClassFacts(t, view, ext, path)
	if err := extension.StockLtree.ValidateExtension(view, ext); err != nil {
		t.Fatal(err)
	}
	if bound, err := routine.BindClassSupport(view, selected); err != nil || !bound.SameIdentity(selected) {
		t.Fatal("installed GiST class did not bind", bound, err)
	}
	if arrayClass, ok := view.LookupOperatorClass(ext.TargetNamespace, ltreeGiSTMethod, "gist__ltree_ops"); !ok ||
		arrayClass.Address() == class.Address() || arrayClass.Family == class.Family || arrayClass.StorageType != class.StorageType {
		t.Fatal("array-input GiST class must be distinct from scalar GiST while sharing ltree_gist storage", arrayClass)
	}

	recipe := ext.Installation
	wantEdges := make(map[pgcatalog.DependEdge]int)
	addEdge := func(from, to ids.ObjectAddress, kind byte) {
		wantEdges[pgcatalog.DependEdge{Dependent: from, Referenced: to, DepType: kind}]++
	}
	for i, name := range []string{
		"ltree_gist", "ltree_gist_in", "ltree_gist_out", "_ltree_gist",
		"ltree_consistent", "ltree_union", "ltree_compress", "ltree_decompress", "ltree_penalty", "ltree_picksplit", "ltree_same", "ltree_gist_options",
		"gist_ltree_ops", "gist_ltree_ops",
	} {
		slot := ltreeGiSTStorageSlot + i
		address := recipe.Members[slot]
		live, canonical := view.Get(address), recipe.Declarations[slot]
		origin := catalog.DescriptorOrigin(live)
		if live == nil || canonical == nil || live.Name() != name || canonical.Name() != name || canonical.Address() != address || live.Namespace() != ext.TargetNamespace ||
			!origin.Valid(address) || origin.Declaration != slot || origin.Installation != recipe || catalog.DescriptorOrigin(canonical) != nil ||
			catalog.ExtensionMembership(live) != ext.Address() || !slices.Contains(ext.Members, address) {
			t.Fatalf("released declaration %d %s: live=%v canonical=%v", slot, name, live, canonical)
		}
		addEdge(address, ext.Address(), 'e')
		// The generated array depends on its base rather than its namespace.
		if slot != ltreeGiSTArraySlot {
			addEdge(address, ext.TargetNamespace, 'n')
		}
	}
	for _, d := range []catalog.Descriptor{class, family} {
		owner, err := extension.OwnerIdentity(view, d)
		if err != nil || owner.Name != ltreeGiSTClassName || owner.Schema != "public" || owner.Signature != "gist" {
			t.Fatal("GiST ownership lost the method-qualified identity", owner, err)
		}
	}

	storage := view.MustType(recipe.Members[ltreeGiSTStorageSlot])
	array := view.MustType(recipe.Members[ltreeGiSTArraySlot])
	if !storage.SQLType.IsLtreeGiST() || storage.SQLType.IsLtree() || !storage.SQLType.Concrete() || storage.Array != array.SQLType.ID() || storage.Owner != ext.Owner ||
		!array.SQLType.IsArray() || !array.SQLType.Concrete() || array.SQLType.Element() != storage.SQLType || array.Owner != storage.Owner || array.Array != 0 {
		t.Fatal("the GiST storage type and its extension-owned array are not nominal companions", storage, array)
	}
	if found, ok := view.LookupArray(storage.SQLType); !ok || found != array.SQLType {
		t.Fatal("array lookup lost the exact companion", found)
	}
	for _, typ := range []*catalog.Type{storage, array} {
		if err := extension.ValidateTypeOrigin(view, typ); err != nil {
			t.Fatal("storage type role did not authenticate", typ.Name(), err)
		}
	}
	storageOID := storage.Address().ObjectID
	input := ltreeGiSTProcedureFacts(t, view, ext, 95, "ltree_gist_in", "2275", storageOID, true)
	output := ltreeGiSTProcedureFacts(t, view, ext, 96, "ltree_gist_out", fmt.Sprint(storageOID), 2275, true)
	if in, out, installed, err := catalog.InstalledTypeIO(view, storage); err != nil || !installed || in != input || out != output {
		t.Fatal("storage I/O did not select the released procedure identities", in, out, err)
	}
	facts, err := pgcatalog.TypeFacts(t.Context(), view, storage, sqltype.OutputEnvironment{})
	if err != nil || facts.Length != -1 || facts.ByValue || facts.Alignment != "i" || facts.Storage != "p" || facts.Kind != "b" || facts.Category != "U" ||
		facts.Input != uint32(input.Address().ObjectID) || facts.Output != uint32(output.Address().ObjectID) || facts.Receive != 0 || facts.Send != 0 {
		t.Fatal("incorrect storage-only type facts", facts, err)
	}
	facts, err = pgcatalog.TypeFacts(t.Context(), view, array, sqltype.OutputEnvironment{})
	if err != nil || facts.Length != -1 || facts.ByValue || facts.Alignment != "i" || facts.Storage != "x" || facts.Kind != "b" || facts.Category != "A" ||
		facts.Element != storage.SQLType.ID() || facts.Input != 750 || facts.Output != 751 {
		t.Fatal("incorrect storage array facts", facts, err)
	}
	addEdge(array.Address(), storage.Address(), 'i')
	addEdge(storage.Address(), input.Address(), 'n')
	addEdge(storage.Address(), output.Address(), 'n')
	addEdge(input.Address(), storage.Address(), 'n')
	addEdge(output.Address(), storage.Address(), 'n')
	addEdge(recipe.Members[98], path.Address(), 'n')     // consistent formal
	addEdge(recipe.Members[99], storage.Address(), 'n')  // union result
	addEdge(recipe.Members[104], storage.Address(), 'n') // same formals deduplicate
	addEdge(class.Address(), storage.Address(), 'n')
	addEdge(class.Address(), path.Address(), 'n')
	addEdge(class.Address(), family.Address(), 'a')

	query := view.MustType(recipe.Members[0])
	textQuery := view.MustType(recipe.Members[6])
	queryArray, ok := view.LookupArray(query.SQLType)
	if !ok || !query.SQLType.IsLquery() || !textQuery.SQLType.IsLtxtquery() || queryArray.Element() != query.SQLType || queryArray.ID() != query.Array {
		t.Fatal("missing independently installed mixed operand roles", query, textQuery, queryArray)
	}
	pathOID, queryOID, textQueryOID, queryArrayOID := class.InputType, query.Address().ObjectID, textQuery.Address().ObjectID, ids.OID(queryArray.ID())
	familyRows := make(map[ids.ObjectAddress]bool)
	for _, spec := range []struct {
		number         int16
		left, right    ids.OID
		operator, proc string
	}{
		{1, pathOID, pathOID, "<", "ltree_lt"},
		{2, pathOID, pathOID, "<=", "ltree_le"},
		{3, pathOID, pathOID, "=", "ltree_eq"},
		{4, pathOID, pathOID, ">=", "ltree_ge"},
		{5, pathOID, pathOID, ">", "ltree_gt"},
		{10, pathOID, pathOID, "@>", "ltree_isparent"},
		{11, pathOID, pathOID, "<@", "ltree_risparent"},
		{12, pathOID, queryOID, "~", "ltq_regex"},
		{13, queryOID, pathOID, "~", "ltq_rregex"},
		{14, pathOID, textQueryOID, "@", "ltxtq_exec"},
		{15, textQueryOID, pathOID, "@", "ltxtq_rexec"},
		{16, pathOID, queryArrayOID, "?", "lt_q_regex"},
		{17, queryArrayOID, pathOID, "?", "lt_q_rregex"},
	} {
		row, ok := view.FamilyOperator(class.Family, spec.left, spec.right, spec.number, 's')
		if !ok || row.Method != ltreeGiSTMethod || row.SortFamily != 0 || row.InternalOwner != (ids.ObjectAddress{}) {
			t.Fatalf("wrong search member %d: %v", spec.number, row)
		}
		sig := fmt.Sprintf("%d,%d", spec.left, spec.right)
		op, found := view.Operator(view.NameAddress(ids.NameKey{ClassID: ids.OperatorClassID, Namespace: ext.TargetNamespace, Name: spec.operator, Signature: sig}))
		proc, hasProc := view.Procedure(view.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: ext.TargetNamespace, Name: spec.proc, Signature: sig}))
		if !found || !hasProc || row.Operator != op.Address().ObjectID || op.Function != proc.Address().ObjectID || op.Left != spec.left || op.Right != spec.right ||
			op.Result != 16 || proc.Result != 16 || !catalog.SameInstallation(op, recipe) || !catalog.SameInstallation(proc, recipe) {
			t.Fatalf("strategy %d did not reuse its original operand roles/operator/procedure: %v %v %v", spec.number, row, op, proc)
		}
		if err := (routine.OperatorProvider{}).Validate(view, op); err != nil {
			t.Fatal("invalid reused operator", spec.number, err)
		}
		familyRows[row.Address()] = true
		addEdge(row.Address(), family.Address(), 'a')
		addEdge(row.Address(), op.Address(), 'a')
	}

	// Family keys are (ltree,ltree), not inferred from the callback formals.
	for _, spec := range []struct {
		number        int16
		slot          int
		name, formals string
		result        ids.OID
		hard, typeDep bool
	}{
		{1, 98, "ltree_consistent", fmt.Sprintf("2281,%d,21,26,2281", pathOID), 16, true, false},
		{2, 99, "ltree_union", "2281,2281", storageOID, true, true},
		{3, 100, "ltree_compress", "2281", 2281, false, true},
		{4, 101, "ltree_decompress", "2281", 2281, false, true},
		{5, 102, "ltree_penalty", "2281,2281,2281", 2281, true, true},
		{6, 103, "ltree_picksplit", "2281,2281", 2281, true, true},
		{7, 104, "ltree_same", fmt.Sprintf("%d,%d,2281", storageOID, storageOID), 2281, true, true},
		{10, ltreeGiSTOptionsSlot, "ltree_gist_options", "2281", 2278, false, true},
	} {
		proc := ltreeGiSTProcedureFacts(t, view, ext, spec.slot, spec.name, spec.formals, spec.result, spec.number != 10)
		row, ok := view.FamilySupport(class.Family, pathOID, pathOID, spec.number)
		owner, flavor := ids.ObjectAddress{}, byte('a')
		if spec.hard {
			owner, flavor = class.Address(), 'n'
		}
		if !ok || row.Function != proc.Address().ObjectID || row.InternalOwner != owner || !row.CatalogVisible {
			t.Fatalf("wrong support member %d: %v", spec.number, row)
		}
		familyRows[row.Address()] = true
		addEdge(row.Address(), proc.Address(), flavor)
		if spec.hard {
			addEdge(row.Address(), class.Address(), 'i')
		} else {
			addEdge(row.Address(), family.Address(), 'a')
		}
		if spec.typeDep {
			addEdge(row.Address(), path.Address(), flavor)
		}
	}
	for address, d := range view.Descriptors() {
		var familyID ids.OID
		switch row := d.(type) {
		case *catalog.OperatorFamilyOperator:
			familyID = row.Family
		case *catalog.OperatorFamilySupport:
			familyID = row.Family
		}
		if familyID == class.Family && (!familyRows[address] || slices.Contains(ext.Members, address) || slices.Contains(recipe.Members, address)) {
			t.Fatal("unexpected GiST family row or direct ownership", d)
		}
	}
	edges, err := pgcatalog.CollectDepend(t.Context(), view, core.NewCatalogRuntime(core.CatalogRuntimeFields{}))
	if err != nil {
		t.Fatal(err)
	}
	gotEdges := make(map[pgcatalog.DependEdge]int)
	for _, edge := range edges {
		if familyRows[edge.Dependent] || slices.Contains(recipe.Members[ltreeGiSTStorageSlot:ltreeGiSTClassSlot+1], edge.Dependent) {
			gotEdges[edge]++
		}
	}
	if !maps.Equal(gotEdges, wantEdges) {
		t.Fatalf("scalar GiST dependency bag:\ngot %v\nwant %v", gotEdges, wantEdges)
	}
}

func ltreeGiSTProcedureFacts(t *testing.T, view catalog.Read, ext *catalog.Extension, slot int, name, signature string, result ids.OID, strict bool) *catalog.Procedure {
	t.Helper()
	proc, ok := view.Procedure(ext.Installation.Members[slot])
	if !ok || proc.Name() != name || proc.Signature != catalog.ProcedureSignature(signature) || proc.Result != result || proc.Strict != strict || proc.Volatility != expr.Immutable ||
		proc.RoutineKind != catalog.FunctionRoutine || proc.Installed.Parallel != 's' || proc.Installed.ReturnsSet || proc.Display.Language != catalog.CRoutineLanguage ||
		proc.Display.Source != name || !proc.Display.HasBinary || proc.Display.Binary != "$libdir/ltree" || proc.Implementation != extension.StockLtree ||
		proc.HostHandler != nil || proc.SQL != nil || proc.SQLBody != nil || proc.Owner != ext.Owner {
		t.Fatalf("wrong released procedure %d %s: %v", slot, name, proc)
	}
	if symbol, err := extension.ProcedureSymbol(view, proc); err != nil || symbol != name {
		t.Fatal("procedure did not authenticate its released symbol", name, symbol, err)
	}
	return proc
}
