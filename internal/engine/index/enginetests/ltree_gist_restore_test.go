package enginetests_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

type ltreeGiSTGraph struct {
	class                 *catalog.OperatorClass
	installation          *catalog.Installation
	input, storage, array *catalog.Type
	objects               []catalog.Descriptor
}

func ltreeGiSTReadGraph(t *testing.T, view catalog.Read, parent *catalog.Relation) ltreeGiSTGraph {
	t.Helper()
	class := ltreeGiSTClass(t, view)
	ext, ok := view.Extension(class.Extension)
	if !ok || ext.Name() != "ltree" || ext.Version != "1.3" || ext.TargetNamespace != class.Namespace() ||
		ext.Installation != class.Origin.Installation || ext.Installation.Cohort != ext.Address() ||
		ext.Installation.Provider != "ltree" || ext.Installation.Version != "1.3" || len(ext.Installation.Members) != 108 {
		t.Fatal("class lost the genuine ltree 1.3 installation", class, ext)
	}
	graph := ltreeGiSTGraph{class: class, installation: ext.Installation}
	addInstalled := func(d catalog.Descriptor, slot int) {
		t.Helper()
		origin := catalog.DescriptorOrigin(d)
		if !origin.Valid(d.Address()) || origin.Installation != ext.Installation || origin.Declaration != slot ||
			catalog.ExtensionMembership(d) != ext.Address() || !slices.Contains(ext.Members, d.Address()) ||
			d.Namespace() != ext.TargetNamespace || view.Get(d.Address()) != d {
			t.Fatalf("%s lost installed declaration %d: %+v", d.Name(), slot, d)
		}
		graph.objects = append(graph.objects, d)
	}
	input, keyType := class.InputType, class.StorageType
	family, ok := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	if !ok || family.Name() != "gist_ltree_ops" || family.Method != 783 || !class.Default || class.Method != 783 {
		t.Fatal("missing current scalar GiST family", family)
	}
	graph.input = view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: input})
	graph.storage = view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: keyType})
	graph.array = view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(graph.storage.Array)})
	if input == keyType || !graph.input.SQLType.IsLtree() || !graph.storage.SQLType.IsLtreeGiST() || graph.storage.SQLType.IsLtree() ||
		graph.storage.Name() != "ltree_gist" || graph.array.Name() != "_ltree_gist" || graph.array.SQLType.Element() != graph.storage.SQLType ||
		parent.Columns[1].Usage.Type != graph.input.SQLType || parent.Columns[2].Usage.Type != graph.storage.SQLType ||
		parent.Columns[3].Usage.Type != graph.array.SQLType {
		t.Fatal("input, storage or associated array does not reference the current nominal descriptor", graph)
	}
	addInstalled(graph.input, 3)
	addInstalled(graph.storage, 94)
	addInstalled(graph.array, 97)
	addInstalled(family, 106)
	addInstalled(class, 107)
	in, out, installed, err := catalog.InstalledTypeIO(view, graph.storage)
	if err != nil || !installed || in.Name() != "ltree_gist_in" || out.Name() != "ltree_gist_out" ||
		in.Signature != "2275" || in.Result != keyType || out.Signature != catalog.ProcedureSignature(fmt.Sprint(keyType)) || out.Result != 2275 {
		t.Fatal("storage I/O did not bind to its current type", in, out, err)
	}
	addInstalled(in, 95)
	addInstalled(out, 96)

	for _, expected := range []struct {
		number      int16
		declaration int
		name        string
		signature   catalog.ProcedureSignature
		result      ids.OID
		loose       bool
	}{
		{1, 98, "ltree_consistent", catalog.ProcedureSignature(fmt.Sprintf("2281,%d,21,26,2281", input)), 16, false},
		{2, 99, "ltree_union", "2281,2281", keyType, false},
		{3, 100, "ltree_compress", "2281", 2281, true},
		{4, 101, "ltree_decompress", "2281", 2281, true},
		{5, 102, "ltree_penalty", "2281,2281,2281", 2281, false},
		{6, 103, "ltree_picksplit", "2281,2281", 2281, false},
		{7, 104, "ltree_same", catalog.ProcedureSignature(fmt.Sprintf("%d,%d,2281", keyType, keyType)), 2281, false},
		{10, 105, "ltree_gist_options", "2281", 2278, true},
	} {
		member, ok := view.FamilySupport(class.Family, input, input, expected.number)
		owner := class.Address()
		if expected.loose {
			owner = ids.ObjectAddress{}
		}
		if !ok || member.Left != input || member.Right != input || member.Family != class.Family ||
			member.Number != expected.number || !member.CatalogVisible || member.InternalOwner != owner {
			t.Fatalf("support %d lost its current input key, family or class owner: %+v", expected.number, member)
		}
		proc := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function})
		if proc.Name() != expected.name || proc.Signature != expected.signature || proc.Result != expected.result || proc.Strict != (expected.number != 10) {
			t.Fatalf("support %d did not reference its current formal/result identities: %+v", expected.number, proc)
		}
		graph.objects = append(graph.objects, member)
		addInstalled(proc, expected.declaration)
	}
	return graph
}

func ltreeGiSTIndependentGraph(t *testing.T, before, after ltreeGiSTGraph, occupied map[ids.OID]bool) {
	t.Helper()
	if before.installation == after.installation || before.installation.IndexAuthority() == after.installation.IndexAuthority() ||
		before.input.SQLType == after.input.SQLType || before.storage.SQLType == after.storage.SQLType || before.array.SQLType == after.array.SQLType ||
		len(before.objects) != len(after.objects) {
		t.Fatal("replacement imported its source's ltree graph/generation")
	}
	for i, source := range before.objects {
		dest := after.objects[i]
		if source == dest || source.Kind() != dest.Kind() || occupied[dest.Address().ObjectID] {
			t.Fatalf("replacement did not remint role %d (%s): %v -> %v", i, source.Name(), source.Address(), dest.Address())
		}
	}
}

func ltreeGiSTFreshPublication(t *testing.T, old, next ltreeGiSTPublication, entries map[int64]storage.IndexEntry, row, version uint64) {
	t.Helper()
	if old.root == next.root || old.heap == next.heap || old.root.Construction == next.root.Construction || len(next.heap.Versions) != len(entries) {
		t.Fatal("restore retained source heap/root authority or dead physical history")
	}
	for id, entry := range entries {
		if uint64(entry.Row) <= row || uint64(entry.Version) <= version {
			t.Fatalf("id %d did not receive fresh destination row/version identities: %+v", id, entry)
		}
	}
}

func ltreeGiSTOpaqueRows(t *testing.T, pub ltreeGiSTPublication, graph ltreeGiSTGraph, entries map[int64]storage.IndexEntry) {
	t.Helper()
	for id, entry := range entries {
		values := pub.heap.Versions[entry.Position].Values
		if values[2] != sqltype.Null(graph.storage.SQLType) || values[3].Type() != graph.array.SQLType {
			t.Fatalf("id %d did not retain current opaque scalar/array ownership", id)
		}
		array := values[3]
		switch id {
		case 1:
			if array.IsNull() || array.ArrayLen() != 1 || array.ArrayElement(0) != sqltype.Null(graph.storage.SQLType) {
				t.Fatal("array's typed NULL element did not remap to its associated storage type")
			}
		case 3:
			if array != sqltype.Null(graph.array.SQLType) {
				t.Fatal("NULL array did not remap to its associated array type")
			}
		case 4:
			if array.IsNull() || array.ArrayLen() != 0 || array.ArrayRank() != 0 {
				t.Fatal("empty array did not survive remint")
			}
		default:
			t.Fatalf("unexpected opaque fixture id %d", id)
		}
	}
}

func TestLtreeGiSTRestoreMembership(t *testing.T) {
	ctx := t.Context()
	source := engine.New()
	ltreeGiSTInstall(t, source)
	for _, q := range []string{
		"CREATE TABLE ltree_restore(id integer, v ltree_root.ltree, opaque ltree_root.ltree_gist, a ltree_root.ltree_gist[])",
		"INSERT INTO ltree_restore VALUES(1,'Top.leaf10.Child',NULL,'{NULL}'),(2,'Other',NULL,NULL),(3,NULL,NULL,NULL),(4,'Top.leaf5.Child',NULL,'{}')",
		"CREATE INDEX ltree_restore_i ON ltree_restore USING gist(v ltree_root.gist_ltree_ops(siglen='4.5')) WITH(buffering=off,fillfactor=80)",
		"UPDATE ltree_restore SET v='Top.leaf5.Child' WHERE id=1",
		"DELETE FROM ltree_restore WHERE id=2",
	} {
		enginetest.Run(t, source, q)
	}
	want := map[int64]ltreeGiSTPath{1: {text: ltreeGiSTMatch}, 3: {null: true}, 4: {text: ltreeGiSTMatch}}
	parent, idx := gistCopyRelation(t, source, "ltree_restore"), gistCopyRelation(t, source, "ltree_restore_i")
	before := source.CatalogRead()
	originalGraph := ltreeGiSTReadGraph(t, before, parent)
	original, originalEntries := ltreeGiSTMembership(t, source, parent, idx, originalGraph.class, want)
	ltreeGiSTOpaqueRows(t, original, originalGraph, originalEntries)
	defer ltreeGiSTHoldRoot(t, original.root)()

	// Equal catalog numbers in a genuinely independent install do not confer
	// authority to supply a typed datum or capture the installed text codec.
	foreign := engine.New()
	ltreeGiSTInstall(t, foreign)
	foreignView := foreign.CatalogRead()
	foreignClass := ltreeGiSTClass(t, foreignView)
	foreignStorage := foreignView.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: foreignClass.StorageType})
	if foreignStorage.Address() != originalGraph.storage.Address() || foreignStorage.SQLType == originalGraph.storage.SQLType ||
		foreignClass.Origin.Installation == originalGraph.installation {
		t.Fatal("fixture did not create equal-OID foreign storage generations")
	}
	foreignNull := sqltype.Null(foreignStorage.SQLType)
	if _, err := foreignNull.Retag(originalGraph.storage.SQLType); err == nil {
		t.Fatal("equal OID let a foreign typed NULL cross into the source installation")
	}
	if _, err := sqltype.ArrayValue(originalGraph.array.SQLType, []sqltype.ArrayDimension{{Lower: 1, Length: 1}}, []sqltype.Value{foreignNull}); err == nil {
		t.Fatal("associated array admitted an equal-OID foreign element")
	}
	if _, err := catalog.CaptureTypeIO(before, foreignStorage.SQLType, sqltype.TypeIOInput); err == nil {
		t.Fatal("equal-OID foreign type acquired source codec authority")
	}
	var dump bytes.Buffer
	if err := engine.Dump(ctx, source, &dump); err != nil {
		t.Fatal(err)
	}
	if err := engine.Reset(ctx, source); err != nil {
		t.Fatal(err)
	}
	reset := source.CatalogRead()
	if reset.Epoch() == before.Epoch() || reset.Get(parent.Address()) != nil || reset.Get(idx.Address()) != nil ||
		before.Get(parent.Address()) != parent || before.Get(idx.Address()) != idx {
		t.Fatal("Reset did not retire the original publication while preserving its captured view")
	}
	row, version := source.Storage.RowFrontier(), source.Storage.VersionFrontier()
	if err := engine.Restore(ctx, source, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	// Uncollided replay exposes the actual staging OIDs of this archive. They
	// need not match the original allocation order before Dump.
	replayParent, replayIdx := gistCopyRelation(t, source, "ltree_restore"), gistCopyRelation(t, source, "ltree_restore_i")
	replayView := source.CatalogRead()
	replayGraph := ltreeGiSTReadGraph(t, replayView, replayParent)
	replay, replayEntries := ltreeGiSTMembership(t, source, replayParent, replayIdx, replayGraph.class, want)
	ltreeGiSTOpaqueRows(t, replay, replayGraph, replayEntries)
	ltreeGiSTIndependentGraph(t, originalGraph, replayGraph, nil)
	ltreeGiSTFreshPublication(t, original, replay, replayEntries, row, version)
	if replayView.CatalogOwner() != before.CatalogOwner() || replayView.Epoch() == reset.Epoch() {
		t.Fatal("same-engine replay failed to publish a new epoch in the same catalog owner")
	}
	defer ltreeGiSTHoldRoot(t, replay.root)()

	target := engine.New()
	temp := enginetest.StartSession(t, target, nil)
	enginetest.SessionSQL(t, temp, "CREATE TEMP TABLE ltree_restore_retained(id integer, v point)")
	enginetest.SessionSQL(t, temp, "CREATE INDEX ltree_restore_retained_i ON ltree_restore_retained USING gist(v)")
	enginetest.SessionSQL(t, temp, "INSERT INTO ltree_restore_retained VALUES(73,'(7,3)')")
	retainedView := target.CatalogRead()
	retainedParent := retainedView.MustRelation(retainedView.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: temp.TemporaryNamespace, Name: "ltree_restore_retained"}))
	retainedIdx := gistCopyIndex(t, target, retainedParent)
	point := "(7,3)"
	retainedWant := map[int64]*string{73: &point}
	retained := gistCopyMembership(t, target, retainedParent, retainedIdx, retainedWant)
	defer ltreeGiSTHoldRoot(t, retained)()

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
		if i == 128 {
			t.Fatal("bounded TEMP allocation did not reach the replay OID range")
		}
		enginetest.SessionSQL(t, temp, fmt.Sprintf("CREATE TEMP TABLE ltree_restore_pad_%d(v integer)", i))
		next := captureRetained()
		if next <= last {
			t.Fatal("TEMP collision allocator made no progress")
		}
		last = next
	}
	for _, d := range collisionObjects {
		if !occupied[d.Address().ObjectID] {
			t.Fatalf("fixture did not collide with replay OID %d for %s", d.Address().ObjectID, d.Name())
		}
	}
	for _, q := range []string{
		"CREATE TABLE ltree_restore_predecessor(id integer, v point)",
		"INSERT INTO ltree_restore_predecessor VALUES(1,'(7,3)')",
		"CREATE INDEX ltree_restore_predecessor_i ON ltree_restore_predecessor USING gist(v)",
	} {
		enginetest.Run(t, target, q)
	}
	predParent, predIdx := gistCopyRelation(t, target, "ltree_restore_predecessor"), gistCopyRelation(t, target, "ltree_restore_predecessor_i")
	predecessorView := target.CatalogRead()
	predecessor := gistCopyMembership(t, target, predParent, predIdx, map[int64]*string{1: &point})
	defer ltreeGiSTHoldRoot(t, predecessor)()
	row, version = target.Storage.RowFrontier(), target.Storage.VersionFrontier()
	if err := engine.Restore(ctx, target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	destParent, destIdx := gistCopyRelation(t, target, "ltree_restore"), gistCopyRelation(t, target, "ltree_restore_i")
	destView := target.CatalogRead()
	destGraph := ltreeGiSTReadGraph(t, destView, destParent)
	restored, restoredEntries := ltreeGiSTMembership(t, target, destParent, destIdx, destGraph.class, want)
	ltreeGiSTOpaqueRows(t, restored, destGraph, restoredEntries)
	ltreeGiSTIndependentGraph(t, replayGraph, destGraph, occupied)
	ltreeGiSTFreshPublication(t, replay, restored, restoredEntries, row, version)
	if destView.CatalogOwner() == replayView.CatalogOwner() || occupied[destParent.Address().ObjectID] || occupied[destIdx.Address().ObjectID] ||
		restored.root == predecessor || restored.root == retained || predecessorView.Get(predIdx.Address()) != predIdx ||
		destView.Get(predIdx.Address()) == predIdx || !reflect.DeepEqual(destIdx.StorageOptions, idx.StorageOptions) {
		t.Fatal("colliding replay retained predecessor authority or lost relation options")
	}
	key := destIdx.SQLIndex.Keys[0]
	if got, ok := index.EffectiveClassSiglen(destView, key); !ok || got != 4 || key.ClassOptions != idx.SQLIndex.Keys[0].ClassOptions {
		t.Fatal("remint did not preserve lexical options under the destination's callback", key.ClassOptions, got, ok)
	}
	if _, err := routine.BindClassSupport(destView, key.Class); err != nil {
		t.Fatal("destination key lost current class support", err)
	}
	if _, err := routine.BindClassSupport(destView, replayIdx.SQLIndex.Keys[0].Class); err == nil {
		t.Fatal("reminted catalog admitted the replay source's class capture")
	}
	defer ltreeGiSTHoldRoot(t, restored.root)()

	var beforeFailure bytes.Buffer
	if err := engine.Dump(ctx, target, &beforeFailure); err != nil {
		t.Fatal(err)
	}
	row, version = target.Storage.RowFrontier(), target.Storage.VersionFrontier()
	assertUnchanged := func() {
		t.Helper()
		if target.CatalogRead().State() != destView.State() || target.Storage.RowFrontier() != row || target.Storage.VersionFrontier() != version {
			t.Fatal("rejected restore changed catalog or allocator frontiers")
		}
		if current, _ := ltreeGiSTMembership(t, target, destParent, destIdx, destGraph.class, want); current != restored {
			t.Fatal("rejected restore changed heap/root publication")
		}
	}
	bad := append(slices.Clone(dump.Bytes()), "\nCREATE INDEX ltree_restore_bad ON public.ltree_restore USING gist(v ltree_root.gist_ltree_ops(siglen=5));"...)
	enginetest.State(t, engine.Restore(ctx, target, bytes.NewReader(bad)), "22023")
	assertUnchanged()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := engine.Restore(cancelled, target, bytes.NewReader(dump.Bytes())); !errors.Is(err, context.Canceled) {
		t.Fatal("precanceled restore did not return context cancellation", err)
	}
	assertUnchanged()
	var afterFailure bytes.Buffer
	if err := engine.Dump(ctx, target, &afterFailure); err != nil || !bytes.Equal(afterFailure.Bytes(), beforeFailure.Bytes()) {
		t.Fatal("failed/canceled restore altered the destination archive", err)
	}

	writer := enginetest.StartSession(t, target, nil)
	enginetest.SessionSQL(t, writer, "BEGIN")
	enginetest.SessionSQL(t, writer, "UPDATE ltree_restore SET v='' WHERE id=1")
	enginetest.SessionSQL(t, writer, "DELETE FROM ltree_restore WHERE id=4")
	enginetest.SessionSQL(t, writer, "INSERT INTO ltree_restore(id,v) VALUES(5,'Top.leaf10.Child')")
	if current, _ := ltreeGiSTMembership(t, target, destParent, destIdx, destGraph.class, want); current != restored {
		t.Fatal("private post-restore writes changed the committed heap/root publication")
	}
	enginetest.SessionSQL(t, writer, "COMMIT")
	afterWrite := map[int64]ltreeGiSTPath{1: {}, 3: {null: true}, 5: {text: ltreeGiSTCollision}}
	maintained, maintainedEntries := ltreeGiSTMembership(t, target, destParent, destIdx, destGraph.class, afterWrite)
	if maintained.root == restored.root || maintainedEntries[1].Row != restoredEntries[1].Row || maintainedEntries[1].Version == restoredEntries[1].Version ||
		maintainedEntries[3].Version != restoredEntries[3].Version || uint64(maintainedEntries[5].Row) <= row {
		t.Fatal("post-restore writes did not publish a new root with exact incarnation changes")
	}
	defer ltreeGiSTHoldRoot(t, maintained.root)()
	enginetest.Run(t, target, "REINDEX INDEX ltree_restore_i")
	rebuiltIdx := gistCopyRelation(t, target, "ltree_restore_i")
	rebuilt, rebuiltEntries := ltreeGiSTMembership(t, target, destParent, rebuiltIdx, destGraph.class, afterWrite)
	if rebuilt.root == maintained.root || rebuilt.root.Construction == maintained.root.Construction || !reflect.DeepEqual(rebuiltEntries, maintainedEntries) {
		t.Fatal("post-write REINDEX did not rebuild exact current membership")
	}
	if got := rebuiltIdx.SQLIndex.Keys[0].ClassOptions; got != key.ClassOptions {
		t.Fatal("post-write REINDEX changed captured class options", got)
	}
	if current, _ := ltreeGiSTMembership(t, source, replayParent, replayIdx, replayGraph.class, want); current != replay {
		t.Fatal("destination restore/writes changed source publication")
	}
	if gistCopyMembership(t, target, retainedParent, retainedIdx, retainedWant) != retained {
		t.Fatal("restoration or writes changed the retained TEMP root")
	}
	rows := enginetest.TransactionRows(t, temp, "SELECT id FROM pg_temp.ltree_restore_retained", 73)
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	currentView := target.CatalogRead()
	for a, d := range retainedObjects {
		if currentView.Get(a) != d {
			t.Fatalf("replacement failed to retain TEMP descriptor %v", a)
		}
	}
	enginetest.LockEmpty(t, source)
	enginetest.LockEmpty(t, target)
}
