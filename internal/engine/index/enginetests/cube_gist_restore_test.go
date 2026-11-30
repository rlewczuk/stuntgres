package enginetests_test

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
)

type cubeGiSTGraph struct {
	class        *catalog.OperatorClass
	installation *catalog.Installation
	// Order follows the explicit roles below, not allocation or recipe order.
	objects []catalog.Descriptor
}

func cubeGiSTClassGraph(t *testing.T, view catalog.Read, parent *catalog.Relation) cubeGiSTGraph {
	t.Helper()
	class := cubeGiSTClass(t, view)
	ext, ok := view.Extension(class.Extension)
	if !ok || ext.Name() != "cube" || ext.Version != "1.5" || ext.TargetNamespace != class.Namespace() ||
		ext.Installation != class.Origin.Installation || ext.Installation.Cohort != ext.Address() ||
		ext.Installation.Provider != "cube" || ext.Installation.Version != "1.5" {
		t.Fatal("class does not belong to the genuine current cube installation", class, ext)
	}
	family, ok := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	if !ok || family.Name() != "gist_cube_ops" || family.Method != 783 {
		t.Fatal("class does not reference the installed GiST family", family)
	}
	input := class.InputType
	typ, ok := view.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: input})
	if !ok || typ.SQLType != parent.Columns[1].Usage.Type || !typ.SQLType.IsCube() || class.StorageType != 0 {
		t.Fatal("index input is not the destination's installed cube", typ)
	}
	graph := cubeGiSTGraph{class: class, installation: ext.Installation}
	addInstalled := func(d catalog.Descriptor) {
		t.Helper()
		origin := catalog.DescriptorOrigin(d)
		if !origin.Valid(d.Address()) || origin.Installation != ext.Installation || catalog.ExtensionMembership(d) != ext.Address() ||
			d.Namespace() != ext.TargetNamespace || !slices.Contains(ext.Members, d.Address()) || view.Get(d.Address()) != d {
			t.Fatalf("%s is not a live declaration of the current cube installation: %+v", d.Name(), d)
		}
		graph.objects = append(graph.objects, d)
	}
	addInstalled(typ)
	addInstalled(class)
	addInstalled(family)

	for _, slot := range []struct {
		number    int16
		name      string
		signature catalog.ProcedureSignature
		result    ids.OID
	}{
		{1, "g_cube_consistent", catalog.ProcedureSignature(fmt.Sprintf("2281,%d,21,26,2281", input)), 16},
		{2, "g_cube_union", "2281,2281", input},
		{5, "g_cube_penalty", "2281,2281,2281", 2281},
		{6, "g_cube_picksplit", "2281,2281", 2281},
		{7, "g_cube_same", catalog.ProcedureSignature(fmt.Sprintf("%d,%d,2281", input, input)), 2281},
		{8, "g_cube_distance", catalog.ProcedureSignature(fmt.Sprintf("2281,%d,21,26,2281", input)), 701},
	} {
		member, ok := view.FamilySupport(class.Family, input, input, slot.number)
		owner := class.Address()
		if slot.number == 8 {
			owner = ids.ObjectAddress{}
		}
		if !ok || member.Family != class.Family || member.Left != input || member.Right != input || member.Number != slot.number || !member.CatalogVisible || member.InternalOwner != owner {
			t.Fatalf("slot %d lost its family association/owner: %+v", slot.number, member)
		}
		proc, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function})
		if !ok || proc.Name() != slot.name || proc.Signature != slot.signature || proc.Result != slot.result {
			t.Fatalf("slot %d no longer references its current procedure: %+v", slot.number, proc)
		}
		graph.objects = append(graph.objects, member)
		addInstalled(proc)
	}
	for _, strat := range []struct {
		number   int16
		name     string
		function string
		right    ids.OID
		purpose  byte
	}{
		{3, "&&", "cube_overlap", input, 's'},
		{6, "=", "cube_eq", input, 's'},
		{7, "@>", "cube_contains", input, 's'},
		{8, "<@", "cube_contained", input, 's'},
		{15, "~>", "cube_coord_llur", 23, 'o'},
		{16, "<#>", "distance_taxicab", input, 'o'},
		{17, "<->", "cube_distance", input, 'o'},
		{18, "<=>", "distance_chebyshev", input, 'o'},
	} {
		member, ok := view.FamilyOperator(class.Family, input, strat.right, strat.number, strat.purpose)
		result, sortFamily := ids.OID(16), ids.OID(0)
		if strat.purpose == 'o' {
			result, sortFamily = 701, 1970
		}
		if !ok || member.Family != class.Family || member.Method != 783 || member.Left != input || member.Right != strat.right ||
			member.Number != strat.number || member.SortFamily != sortFamily || member.InternalOwner != (ids.ObjectAddress{}) {
			t.Fatalf("strategy %d lost its family association: %+v", strat.number, member)
		}
		op, ok := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator})
		if !ok || op.Name() != strat.name || op.Left != input || op.Right != strat.right || op.Result != result {
			t.Fatalf("strategy %d no longer references its installed operator: %+v", strat.number, op)
		}
		proc, ok := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: op.Function})
		if !ok || proc.Name() != strat.function || proc.Result != result || proc.Signature != catalog.ProcedureSignature(fmt.Sprintf("%d,%d", input, strat.right)) {
			t.Fatalf("strategy %d lost its scalar backing procedure: %+v", strat.number, proc)
		}
		graph.objects = append(graph.objects, member)
		addInstalled(op)
		addInstalled(proc)
	}
	return graph
}

func cubeGiSTIndependentGraph(t *testing.T, old, next cubeGiSTGraph, collisions map[ids.OID]bool) {
	t.Helper()
	if next.installation == old.installation || len(next.objects) != len(old.objects) {
		t.Fatal("replacement did not install an independent cube recipe graph")
	}
	for i, before := range old.objects {
		after := next.objects[i]
		if before == after || before.Kind() != after.Kind() || collisions[after.Address().ObjectID] {
			t.Fatalf("replacement did not remint role %d (%s): %v -> %v", i, before.Name(), before.Address(), after.Address())
		}
		if origin := catalog.DescriptorOrigin(before); origin != nil {
			if catalog.DescriptorOrigin(after).Declaration != origin.Declaration {
				t.Fatalf("recipe declaration changed for %s", before.Name())
			}
		}
	}
}

func cubeGiSTNewPublication(t *testing.T, old, next cubeGiSTState, entries map[int64]storage.IndexEntry, rowFrontier, versionFrontier uint64) {
	t.Helper()
	if next.root == old.root || next.heap == old.heap || next.root.Construction == old.root.Construction || len(next.heap.Versions) != len(entries) {
		t.Fatal("restore retained predecessor authority or physical dead versions")
	}
	for id, entry := range entries {
		if uint64(entry.Row) <= rowFrontier || uint64(entry.Version) <= versionFrontier {
			t.Fatalf("id %d did not acquire fresh destination row/version identities: %+v", id, entry)
		}
	}
}

func TestCubeGiSTRestoreMembership(t *testing.T) {
	ctx := t.Context()
	source := engine.New()
	for _, q := range []string{
		"CREATE SCHEMA cube_root",
		"CREATE EXTENSION cube WITH SCHEMA cube_root",
		"CREATE TABLE cube_restore(id integer, v cube_root.cube)",
		"INSERT INTO cube_restore VALUES(1,'(8)'),(2,'(9)'),(3,NULL),(4,'(3,1),(1,4)')",
		"CREATE INDEX cube_restore_i ON cube_restore USING gist(v cube_root.gist_cube_ops) WITH(buffering=off,fillfactor=80)",
		"UPDATE cube_restore SET v='(3,1),(1,4)' WHERE id=1",
		"DELETE FROM cube_restore WHERE id=2",
	} {
		enginetest.Run(t, source, q)
	}
	want := map[int64]string{1: cubeGiSTReversed, 3: "", 4: cubeGiSTReversed}
	parent, idx := gistCopyRelation(t, source, "cube_restore"), gistCopyRelation(t, source, "cube_restore_i")
	beforeView := source.CatalogRead()
	originalGraph := cubeGiSTClassGraph(t, beforeView, parent)
	original, _ := cubeGiSTMembership(t, source, parent, idx, originalGraph.class, want)
	defer cubeGiSTHoldRoot(t, original.root)()
	var dump bytes.Buffer
	if err := engine.Dump(ctx, source, &dump); err != nil {
		t.Fatal(err)
	}

	// Restore within the same engine checks a new logical catalog generation.
	// This uncollided replay also exposes the actual input OIDs of the dump,
	// since declaration allocation in the staging engine need not match setup.
	if err := engine.Reset(ctx, source); err != nil {
		t.Fatal(err)
	}
	reset := source.CatalogRead()
	if reset.Get(parent.Address()) != nil || reset.Get(idx.Address()) != nil || reset.Epoch() == beforeView.Epoch() {
		t.Fatal("Reset did not retire the original cube publication")
	}
	row, version := source.Storage.RowFrontier(), source.Storage.VersionFrontier()
	if err := engine.Restore(ctx, source, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	replayParent, replayIdx := gistCopyRelation(t, source, "cube_restore"), gistCopyRelation(t, source, "cube_restore_i")
	replayView := source.CatalogRead()
	replayGraph := cubeGiSTClassGraph(t, replayView, replayParent)
	replay, replayEntries := cubeGiSTMembership(t, source, replayParent, replayIdx, replayGraph.class, want)
	cubeGiSTIndependentGraph(t, originalGraph, replayGraph, nil)
	cubeGiSTNewPublication(t, original, replay, replayEntries, row, version)
	if replayView.CatalogOwner() != beforeView.CatalogOwner() || replayView.Epoch() == reset.Epoch() ||
		replayParent.Columns[1].Usage.Type == parent.Columns[1].Usage.Type || !reflect.DeepEqual(replayIdx.StorageOptions, idx.StorageOptions) {
		t.Fatal("same-engine replay did not publish new type/catalog authority with the original options")
	}
	defer cubeGiSTHoldRoot(t, replay.root)()

	target := engine.New()
	temp := enginetest.StartSession(t, target, nil)
	enginetest.SessionSQL(t, temp, "CREATE TEMP TABLE cube_restore_retained(id integer, v point)")
	enginetest.SessionSQL(t, temp, "CREATE INDEX cube_restore_retained_i ON cube_restore_retained USING gist(v)")
	enginetest.SessionSQL(t, temp, "INSERT INTO cube_restore_retained VALUES(73,'(7,3)')")
	retainedView := target.CatalogRead()
	retainedAddress, ok := retainedView.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: temp.TemporaryNamespace, Name: "cube_restore_retained"})
	if !ok {
		t.Fatal("fixture did not publish the real TEMP table")
	}
	retainedParent := retainedView.MustRelation(retainedAddress)
	retainedIdx := gistCopyIndex(t, target, retainedParent)
	point := "(7,3)"
	retainedWant := map[int64]*string{73: &point}
	retained := gistCopyMembership(t, target, retainedParent, retainedIdx, retainedWant)
	defer cubeGiSTHoldRoot(t, retained)()

	// Fill a bounded range using genuine retained descriptors, and require
	// observed collision for every role before claiming an ordinal remint.
	collisionObjects := append(slices.Clone(replayGraph.objects), replayParent, replayIdx)
	var maximum ids.OID
	for _, d := range collisionObjects {
		maximum = max(maximum, d.Address().ObjectID)
	}
	var retainedObjects map[ids.ObjectAddress]catalog.Descriptor
	var occupied map[ids.OID]bool
	captureRetained := func() (last ids.OID) {
		view := target.CatalogRead()
		namespaces := make(map[ids.ObjectAddress]bool)
		for a := range view.TemporaryNamespaces() {
			namespaces[a] = true
		}
		retainedObjects, occupied = make(map[ids.ObjectAddress]catalog.Descriptor), make(map[ids.OID]bool)
		for a, d := range view.Descriptors() {
			if namespaces[a] || namespaces[d.Namespace()] {
				retainedObjects[a], occupied[a.ObjectID] = d, true
				last = max(last, a.ObjectID)
			}
		}
		return last
	}
	last := captureRetained()
	for i := 0; last < maximum; i++ {
		enginetest.SessionSQL(t, temp, fmt.Sprintf("CREATE TEMP TABLE cube_restore_pad_%d(v integer)", i))
		if next := captureRetained(); next <= last {
			t.Fatal("TEMP collision allocator made no progress")
		} else {
			last = next
		}
	}
	for _, d := range collisionObjects {
		if !occupied[d.Address().ObjectID] {
			t.Fatalf("fixture did not occupy replay OID %d for %s", d.Address().ObjectID, d.Name())
		}
	}

	enginetest.Run(t, target, "CREATE TABLE cube_restore_predecessor(id integer, v point)")
	enginetest.Run(t, target, "INSERT INTO cube_restore_predecessor VALUES(1,'(7,3)')")
	enginetest.Run(t, target, "CREATE INDEX cube_restore_predecessor_i ON cube_restore_predecessor USING gist(v)")
	predParent, predIdx := gistCopyRelation(t, target, "cube_restore_predecessor"), gistCopyRelation(t, target, "cube_restore_predecessor_i")
	predecessor := gistCopyMembership(t, target, predParent, predIdx, map[int64]*string{1: &point})
	defer cubeGiSTHoldRoot(t, predecessor)()
	row, version = target.Storage.RowFrontier(), target.Storage.VersionFrontier()
	if err := engine.Restore(ctx, target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	destParent, destIdx := gistCopyRelation(t, target, "cube_restore"), gistCopyRelation(t, target, "cube_restore_i")
	destView := target.CatalogRead()
	destGraph := cubeGiSTClassGraph(t, destView, destParent)
	restored, restoredEntries := cubeGiSTMembership(t, target, destParent, destIdx, destGraph.class, want)
	cubeGiSTIndependentGraph(t, replayGraph, destGraph, occupied)
	cubeGiSTNewPublication(t, replay, restored, restoredEntries, row, version)
	if destView.CatalogOwner() == replayView.CatalogOwner() || occupied[destParent.Address().ObjectID] || occupied[destIdx.Address().ObjectID] ||
		destParent.Columns[1].Usage.Type == replayParent.Columns[1].Usage.Type || restored.root == predecessor || restored.root == retained ||
		!reflect.DeepEqual(destIdx.StorageOptions, idx.StorageOptions) {
		t.Fatal("colliding restore did not publish destination-owned index, heap and type identities")
	}
	if _, err := routine.BindClassSupport(destView, destIdx.SQLIndex.Keys[0].Class); err != nil {
		t.Fatal("destination's published key lacks current class support", err)
	}
	if _, err := routine.BindClassSupport(destView, replayIdx.SQLIndex.Keys[0].Class); err == nil {
		t.Fatal("reminted catalog admitted the source's class capture")
	}
	defer cubeGiSTHoldRoot(t, restored.root)()

	bad := append(slices.Clone(dump.Bytes()), "\nALTER INDEX public.cube_restore_i SET(fillfactor=9);"...)
	row, version = target.Storage.RowFrontier(), target.Storage.VersionFrontier()
	err := engine.Restore(ctx, target, bytes.NewReader(bad))
	var diagnostic interface{ SQLState() string }
	if !errors.As(err, &diagnostic) || diagnostic.SQLState() != "22023" || target.CatalogRead().State() != destView.State() ||
		target.Storage.RowFrontier() != row || target.Storage.VersionFrontier() != version {
		t.Fatal("late restore rejection did not preserve destination catalog", err)
	}
	if current, _ := cubeGiSTMembership(t, target, destParent, destIdx, destGraph.class, want); current != restored {
		t.Fatal("late restore rejection replaced the destination heap or root")
	}
	for _, q := range []string{
		"UPDATE cube_restore SET v='(0,0)' WHERE id=1",
		"DELETE FROM cube_restore WHERE id=4",
		"INSERT INTO cube_restore VALUES(5,'(2)')",
	} {
		enginetest.Run(t, target, q)
	}
	destWant := map[int64]string{1: "(0,0)", 3: "", 5: "(2)"}
	maintained, _ := cubeGiSTMembership(t, target, destParent, destIdx, destGraph.class, destWant)
	if maintained.root == restored.root {
		t.Fatal("destination writes did not advance the restored root")
	}
	if current, _ := cubeGiSTMembership(t, source, replayParent, replayIdx, replayGraph.class, want); current != replay {
		t.Fatal("foreign replay or destination DML replaced source publication")
	}
	if gistCopyMembership(t, target, retainedParent, retainedIdx, retainedWant) != retained {
		t.Fatal("restore or destination DML replaced the live TEMP root")
	}
	rows := enginetest.TransactionRows(t, temp, "SELECT id FROM pg_temp.cube_restore_retained", 73)
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	currentView := target.CatalogRead()
	for a, d := range retainedObjects {
		if currentView.Get(a) != d {
			t.Fatalf("replacement did not retain actual TEMP descriptor %v", a)
		}
	}
	enginetest.LockEmpty(t, source)
	enginetest.LockEmpty(t, target)
}
