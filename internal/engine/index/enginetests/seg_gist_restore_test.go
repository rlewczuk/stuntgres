package enginetests_test

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type segGiSTGraph struct {
	ext     *catalog.Extension
	objects []catalog.Descriptor // Sealed slots, array, hard and loose rows, parent, index.
}

func assertSegGiSTGraph(t *testing.T, e *core.Engine, s segGiSTSnapshot) segGiSTGraph {
	t.Helper()
	view := s.view
	class := segGiSTClass(t, view, "gist_seg_ops")
	family, ok := view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	if !ok || family.Name() != "gist_seg_ops" || family.Method != segGiSTMethod || class.StorageType != 0 {
		t.Fatal("invalid destination class/family association", class, family)
	}
	ext, ok := view.Extension(class.Extension)
	if !ok || ext.Name() != "seg" || ext.Version != "1.4" || ext.TargetNamespace != class.Namespace() || ext.Installation == nil ||
		ext.Installation.Cohort != ext.Address() || ext.Installation.Provider != "seg" || ext.Installation.Version != "1.4" ||
		len(ext.Members) != 27 || len(ext.Installation.Members) != 26 || len(ext.Installation.Declarations) != 26 ||
		len(ext.Installation.FamilyMembers) != 13 {
		t.Fatal("invalid destination seg installation", ext)
	}
	selected := s.idx.SQLIndex.Keys[0].Class
	if !s.idx.SQLIndex.Keys[0].ExplicitClass || selected.OID() != uint32(class.Address().ObjectID) || view.Get(s.idx.SQLIndex.Parent) != s.parent {
		t.Fatal("restored index did not bind the destination class and table", s.idx)
	}
	if bound, err := routine.BindClassSupport(view, selected); err != nil || !bound.SameIdentity(selected) {
		t.Fatal("destination's published class capture has no installed support", bound, err)
	}
	options := s.idx.StorageOptions
	if len(options.Base) != 2 || len(options.Toast) != 0 ||
		!slices.Contains(options.Base, catalog.RelationOption{Name: "buffering", Text: "off", Kind: catalog.RelationOptionEnum, Enum: "off"}) ||
		!slices.Contains(options.Base, catalog.RelationOption{Name: "fillfactor", Text: "80", Kind: catalog.RelationOptionInteger, Integer: 80}) {
		t.Fatal("explicit buffering/fillfactor did not survive", options)
	}

	g := segGiSTGraph{ext: ext, objects: make([]catalog.Descriptor, 0, 42)}
	var required []pgcatalog.DependEdge
	edge := func(from, to ids.ObjectAddress, kind byte) {
		required = append(required, pgcatalog.DependEdge{Dependent: from, Referenced: to, DepType: kind})
	}
	for slot, address := range ext.Installation.Members {
		d := view.Get(address)
		origin := catalog.DescriptorOrigin(d)
		if d == nil || !origin.Valid(address) || origin.Installation != ext.Installation || origin.Declaration != slot ||
			d.Namespace() != ext.TargetNamespace || !slices.Contains(ext.Members, address) || catalog.ExtensionMembership(d) != ext.Address() {
			t.Fatalf("role %d did not recover the live installed owner: %+v", slot, d)
		}
		g.objects = append(g.objects, d)
		edge(address, ext.Address(), 'e')
	}
	base, ok := g.objects[0].(*catalog.Type)
	if !ok || base.SQLType != s.parent.Columns[1].Usage.Type || !base.SQLType.IsSeg() || class.InputType != base.Address().ObjectID ||
		g.objects[24] != family || g.objects[25] != class {
		t.Fatal("destination table, family or class did not use its actual nominal seg declaration")
	}
	array := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
	if array.Origin != nil || array.SQLType.Element() != base.SQLType || array.Namespace() != ext.TargetNamespace ||
		array.Extension != ext.Address() || !slices.Contains(ext.Members, array.Address()) || slices.Contains(ext.Installation.Members, array.Address()) {
		t.Fatal("destination array lost its reciprocal, unsealed ownership", array)
	}
	g.objects = append(g.objects, array)
	edge(array.Address(), ext.Address(), 'e')
	edge(class.Address(), family.Address(), 'a')
	edge(class.Address(), base.Address(), 'n')
	edge(s.idx.Address(), class.Address(), 'n')

	input := class.InputType
	for i, spec := range []struct {
		number    int16
		name      string
		signature catalog.ProcedureSignature
		result    ids.OID
	}{
		{1, "gseg_consistent", catalog.ProcedureSignature(fmt.Sprintf("2281,%d,21,26,2281", input)), 16},
		{2, "gseg_union", "2281,2281", input},
		{5, "gseg_penalty", "2281,2281,2281", 2281},
		{6, "gseg_picksplit", "2281,2281", 2281},
		{7, "gseg_same", catalog.ProcedureSignature(fmt.Sprintf("%d,%d,2281", input, input)), 2281},
	} {
		member, ok := view.FamilySupport(class.Family, input, input, spec.number)
		proc, owned := g.objects[19+i].(*catalog.Procedure)
		sealed, declared := ext.Installation.Declarations[19+i].(*catalog.Procedure)
		if !ok || !owned || !declared || member.Function != proc.Address().ObjectID || member.Family != class.Family ||
			member.Left != input || member.Right != input || member.Number != spec.number || !member.CatalogVisible || member.InternalOwner != class.Address() ||
			proc.Name() != spec.name || proc.Signature != spec.signature || proc.Result != spec.result ||
			sealed.Address() != proc.Address() || sealed.Signature != spec.signature || sealed.Result != spec.result {
			t.Fatalf("support %d did not recover its exact destination formals, result and INTERNAL class owner: %+v / %+v", spec.number, proc, member)
		}
		g.objects = append(g.objects, member)
		edge(member.Address(), class.Address(), 'i')
		edge(member.Address(), proc.Address(), 'n')
		if spec.number == 2 || spec.number == 5 || spec.number == 6 {
			edge(member.Address(), base.Address(), 'n')
		}
	}
	for i, slot := range []int{11, 13, 16, 14, 12, 15, 17, 18} {
		member, ok := view.FamilyOperator(class.Family, input, input, int16(i+1), 's')
		op, owned := g.objects[slot].(*catalog.Operator)
		if !ok || !owned || member.Operator != op.Address().ObjectID || member.Method != segGiSTMethod || member.Family != class.Family ||
			member.Left != input || member.Right != input || member.SortFamily != 0 || member.InternalOwner != (ids.ObjectAddress{}) {
			t.Fatalf("strategy %d did not recover its installed scalar operator and loose ownership: %+v", i+1, member)
		}
		g.objects = append(g.objects, member)
		edge(member.Address(), family.Address(), 'a')
		edge(member.Address(), op.Address(), 'a')
	}
	g.objects = append(g.objects, s.parent, s.idx)
	edges, err := pgcatalog.CollectDepend(t.Context(), view, core.NewCatalogRuntime(core.CatalogRuntimeFields{Engine: e}))
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[pgcatalog.DependEdge]int, len(required))
	for _, d := range required {
		counts[d] = 0
	}
	for _, d := range edges {
		if count, tracked := counts[d]; tracked {
			counts[d] = count + 1
		}
	}
	for _, d := range required {
		if counts[d] != 1 {
			t.Fatalf("wanted one live destination edge %+v, got %d", d, counts[d])
		}
	}
	return g
}

func assertSegGiSTNewGeneration(t *testing.T, old, next segGiSTSnapshot, oldGraph, newGraph segGiSTGraph, entries map[int64]storage.IndexEntry, frontier segGiSTSnapshot) {
	t.Helper()
	if next.view.State() == old.view.State() || next.view.State() == frontier.view.State() || next.view.Epoch() == frontier.view.Epoch() ||
		newGraph.ext == oldGraph.ext || newGraph.ext.Installation == oldGraph.ext.Installation || next.parent.Columns[1].Usage.Type == old.parent.Columns[1].Usage.Type ||
		next.parent == old.parent || next.idx == old.idx || next.heap == old.heap || next.root == old.root || next.root.Construction == old.root.Construction ||
		len(next.versions) != len(entries) || len(newGraph.objects) != len(oldGraph.objects) {
		t.Fatal("Restore did not publish new catalog, descriptor, heap and construction authority")
	}
	for slot, d := range newGraph.objects {
		if oldGraph.objects[slot] == d || oldGraph.objects[slot].Kind() != d.Kind() || next.view.Get(d.Address()) != d {
			t.Fatalf("destination role %d did not install an independent live descriptor: %+v", slot, d)
		}
	}
	for id, entry := range entries {
		if uint64(entry.Row) <= frontier.row || uint64(entry.Version) <= frontier.version {
			t.Fatalf("row %d did not acquire destination RowID/VersionID: %+v", id, entry)
		}
	}
}

func occupySegGiSTReplayOIDs(t *testing.T, e *core.Engine, temp *session.Session, objects []catalog.Descriptor) (map[ids.ObjectAddress]catalog.Descriptor, map[ids.OID]bool) {
	t.Helper()
	var maximum ids.OID
	for _, d := range objects {
		maximum = max(maximum, d.Address().ObjectID)
	}
	occupied := make(map[ids.OID]bool)
	retained := make(map[ids.ObjectAddress]catalog.Descriptor)
	collect := func() (last ids.OID) {
		view := e.CatalogRead()
		namespaces := make(map[ids.ObjectAddress]bool)
		for ns := range view.TemporaryNamespaces() {
			namespaces[ns] = true
		}
		for a, d := range view.Descriptors() {
			if namespaces[a] || namespaces[d.Namespace()] {
				retained[a], occupied[a.ObjectID] = d, true
				last = max(last, a.ObjectID)
			}
		}
		return last
	}
	for n, last := 0, collect(); last < maximum; n++ {
		if n == 96 {
			t.Fatal("retained TEMP DDL did not reach the observed replay OID range")
		}
		enginetest.SessionSQL(t, temp, fmt.Sprintf("CREATE TEMP TABLE seg_restore_pad_%d(v integer)", n))
		next := collect()
		if next <= last {
			t.Fatal("real TEMP descriptors did not advance the occupied range")
		}
		last = next
	}
	for _, d := range objects {
		if !occupied[d.Address().ObjectID] {
			t.Fatalf("no retained TEMP object occupies replay OID %d (%s)", d.Address().ObjectID, d.Name())
		}
	}
	return retained, occupied
}

func TestSegGiSTRestoreMembership(t *testing.T) {
	ctx := t.Context()
	source := engine.New()
	for _, q := range []string{
		"CREATE SCHEMA seg_root",
		"CREATE EXTENSION seg WITH SCHEMA seg_root",
		"CREATE TABLE seg_restore(id integer, v seg_root.seg)",
		"INSERT INTO seg_restore VALUES(1,'~0'),(2,'2'),(3,NULL),(4,'-0.0'),(5,'1.0 .. 1.00'),(6,'1.0')",
		"CREATE INDEX seg_restore_i ON seg_restore USING gist(v seg_root.gist_seg_ops) WITH(buffering=off,fillfactor=80)",
		"UPDATE seg_restore SET v='.. 0' WHERE id=1",
		"DELETE FROM seg_restore WHERE id=2",
	} {
		enginetest.Run(t, source, q)
	}
	want := map[int64]sqltype.SegDatum{1: segGiSTOpenLow, 3: {}, 4: segGiSTNegZero, 5: segGiSTPrecise, 6: segGiSTPoint}
	capture := func(e *core.Engine) segGiSTSnapshot {
		t.Helper()
		return captureSegGiST(e, gistCopyRelation(t, e, "seg_restore").Address(), gistCopyRelation(t, e, "seg_restore_i").Address())
	}
	original := capture(source)
	assertSegGiSTMembership(t, original, want)
	originalGraph := assertSegGiSTGraph(t, source, original)
	defer holdSegGiST(t, original)()
	var dump bytes.Buffer
	if err := engine.Dump(ctx, source, &dump); err != nil {
		t.Fatal(err)
	}

	// Reset retires the original generation. The uncollided replay discovers
	// the true staging OIDs, which need not be the source's setup OIDs.
	if err := engine.Reset(ctx, source); err != nil {
		t.Fatal(err)
	}
	reset := captureSegGiST(source, original.parent.Address(), original.idx.Address())
	if reset.parent != nil || reset.idx != nil || reset.heap != nil || reset.root != nil || reset.view.Epoch() == original.view.Epoch() {
		t.Fatal("Reset did not retire the original persistent publication")
	}
	if err := engine.Restore(ctx, source, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	replay := capture(source)
	replayEntries := assertSegGiSTMembership(t, replay, want)
	replayGraph := assertSegGiSTGraph(t, source, replay)
	assertSegGiSTNewGeneration(t, original, replay, originalGraph, replayGraph, replayEntries, reset)
	if replay.view.CatalogOwner() != original.view.CatalogOwner() {
		t.Fatal("same-engine replay unexpectedly changed owners")
	}
	defer holdSegGiST(t, replay)()

	target := engine.New()
	temp := enginetest.StartSession(t, target, nil)
	for _, q := range []string{
		"CREATE TEMP TABLE seg_restore_temp(id integer, v point)",
		"CREATE INDEX seg_restore_temp_i ON seg_restore_temp USING gist(v)",
		"INSERT INTO seg_restore_temp VALUES(73,'(7,3)')",
	} {
		enginetest.SessionSQL(t, temp, q)
	}
	tempView := target.CatalogRead()
	tempParentAddress := tempView.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: temp.TemporaryNamespace, Name: "seg_restore_temp"})
	tempIndexAddress := tempView.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: temp.TemporaryNamespace, Name: "seg_restore_temp_i"})
	retained := captureSegGiST(target, tempParentAddress, tempIndexAddress)
	point := "(7,3)"
	tempWant := map[int64]*string{73: &point}
	if retained.parent == nil || retained.idx == nil || gistCopyMembership(t, target, retained.parent, retained.idx, tempWant) != retained.root {
		t.Fatal("missing actual retained TEMP publication")
	}
	defer holdSegGiST(t, retained)()
	retainedObjects, occupied := occupySegGiSTReplayOIDs(t, target, temp, replayGraph.objects)
	frontier := captureSegGiST(target, tempParentAddress, tempIndexAddress)
	if err := engine.Restore(ctx, target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	dest := capture(target)
	destEntries := assertSegGiSTMembership(t, dest, want)
	destGraph := assertSegGiSTGraph(t, target, dest)
	assertSegGiSTNewGeneration(t, replay, dest, replayGraph, destGraph, destEntries, frontier)
	if dest.view.CatalogOwner() == replay.view.CatalogOwner() {
		t.Fatal("independent replay retained source catalog owner")
	}
	for i, d := range destGraph.objects {
		if occupied[d.Address().ObjectID] || d.Address().ObjectID == replayGraph.objects[i].Address().ObjectID {
			t.Fatalf("occupied replay role %d (%s) did not remint: %v", i, d.Name(), d.Address())
		}
	}
	destKey := dest.idx.SQLIndex.Keys[0].Class
	if destKey.IndexAuthority() == nil || destKey.IndexAuthority() != destGraph.ext.Installation.IndexAuthority() ||
		destKey.IndexAuthority() == originalGraph.ext.Installation.IndexAuthority() ||
		destKey.IndexAuthority() == replayGraph.ext.Installation.IndexAuthority() {
		t.Fatal("reminted destination index did not carry its own installation authority")
	}
	for _, forgedAuthority := range []*sqltype.IndexAuthority{nil, replayGraph.ext.Installation.IndexAuthority()} {
		forged := sqltype.NewIndexClass(sqltype.IndexClassDefinition{
			OID: destKey.OID(), Method: destKey.MethodOID(), Family: destKey.FamilyOID(), Input: destKey.InputOID(),
			Storage: destKey.StorageOID(), Name: destKey.Name, FamilyName: destKey.Family, Authority: forgedAuthority, GiST: true,
		})
		if _, err := routine.BindClassSupport(dest.view, forged); err == nil {
			t.Fatal("destination admitted a forged or pre-remint authority token on destination OIDs")
		}
	}
	for _, sourceCapture := range []segGiSTSnapshot{original, replay} {
		key := sourceCapture.idx.SQLIndex.Keys[0].Class
		if _, err := routine.BindClassSupport(dest.view, key); err == nil {
			t.Fatal("destination silently rebound a foreign class capture")
		}
		if bound, err := routine.BindClassSupport(sourceCapture.view, key); err != nil || !bound.SameIdentity(key) {
			t.Fatal("captured source catalog lost its own class authority", err)
		}
	}
	defer holdSegGiST(t, dest)()

	assertTEMP := func() {
		t.Helper()
		current := captureSegGiST(target, tempParentAddress, tempIndexAddress)
		if !current.sameStorage(retained) || gistCopyMembership(t, target, current.parent, current.idx, tempWant) != retained.root {
			t.Fatal("restore or restored writes replaced the live TEMP heap/root")
		}
		for a, d := range retainedObjects {
			if current.view.Get(a) != d {
				t.Fatalf("replacement did not retain actual TEMP descriptor %v", a)
			}
		}
	}
	assertTEMP()
	bad := append(slices.Clone(dump.Bytes()), "\nCREATE INDEX seg_restore_rejected ON public.seg_restore USING gist(v) WITH(fillfactor=9);\n"...)
	err := engine.Restore(ctx, target, bytes.NewReader(bad))
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "22023" || diagnostic.Message != `value 9 out of bounds for option "fillfactor"` ||
		diagnostic.Detail != `Valid values are between "10" and "100".` {
		t.Fatal("late Restore did not reach the invalid index option", err)
	}
	afterFailure := capture(target)
	if !afterFailure.samePublication(dest) || afterFailure.row != dest.row || afterFailure.version != dest.version ||
		afterFailure.view.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: dest.parent.Namespace(), Name: "seg_restore_rejected"}) != (ids.ObjectAddress{}) {
		t.Fatal("late Restore rejection changed the destination catalog, heap, index or frontiers")
	}
	assertTEMP()

	previous, entries := dest, destEntries
	for _, step := range []struct {
		query string
		id    int64
		value sqltype.SegDatum
	}{
		{"UPDATE seg_restore SET v='~0' WHERE id=1", 1, segGiSTMarked},
		{"INSERT INTO seg_restore VALUES(7,'0 ..')", 7, segGiSTOpenHigh},
		{"DELETE FROM seg_restore WHERE id=5", 5, sqltype.SegDatum{}},
	} {
		enginetest.Run(t, target, step.query)
		if step.value == (sqltype.SegDatum{}) {
			delete(want, step.id)
		} else {
			want[step.id] = step.value
		}
		next := capture(target)
		nextEntries := assertSegGiSTMembership(t, next, want)
		if next.heap != previous.heap || next.generation <= previous.generation || next.root == previous.root ||
			next.root.Construction != dest.root.Construction || next.view.Epoch() != dest.view.Epoch() {
			t.Fatal("restored DML did not maintain the existing destination recipe", step.query)
		}
		segGiSTSameEntries(t, entries, nextEntries, step.id)
		old, existed := entries[step.id]
		now, present := nextEntries[step.id]
		switch {
		case existed && present:
			if old.Row != now.Row || uint64(now.Version) <= previous.version {
				t.Fatal("restored UPDATE did not keep its RowID and assign a fresh version")
			}
		case present:
			if uint64(now.Row) <= previous.row || uint64(now.Version) <= previous.version {
				t.Fatal("restored INSERT did not assign fresh row/version identities")
			}
		case existed:
			if end, ok := next.ends.Lookup(old.Row, old.Version); !ok || end.End != next.commit {
				t.Fatal("restored DELETE did not end the selected version at publication")
			}
		default:
			t.Fatal("restored DML did not touch its intended logical row")
		}
		previous, entries = next, nextEntries
		assertTEMP()
	}
	if !capture(source).samePublication(replay) {
		t.Fatal("foreign replay or destination DML replaced the source publication")
	}
	rows := enginetest.TransactionRows(t, temp, "SELECT id FROM pg_temp.seg_restore_temp", 73)
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	enginetest.LockEmpty(t, source)
	enginetest.LockEmpty(t, target)

	t.Run("reused_family_remint", func(t *testing.T) {
		src := engine.New()
		for _, q := range []string{
			"CREATE SCHEMA seg_root",
			"CREATE OPERATOR FAMILY seg_root.gist_seg_ops USING gist",
			"ALTER OPERATOR FAMILY seg_root.gist_seg_ops USING gist ADD FUNCTION 9 (point,point) pg_catalog.gist_point_fetch(internal)",
			"CREATE EXTENSION seg WITH SCHEMA seg_root",
			"ALTER OPERATOR FAMILY seg_root.gist_seg_ops USING gist DROP OPERATOR 3(seg_root.seg,seg_root.seg)",
			"ALTER OPERATOR FAMILY seg_root.gist_seg_ops USING gist ADD OPERATOR 9 seg_root.&&(seg_root.seg,seg_root.seg)",
			"CREATE TABLE seg_reused(id integer, v seg_root.seg)",
			"INSERT INTO seg_reused VALUES(1,'~0'),(2,NULL)",
			"CREATE INDEX seg_reused_i ON seg_reused USING gist(v seg_root.gist_seg_ops)",
		} {
			enginetest.Run(t, src, q)
		}
		var reusedDump bytes.Buffer
		if err := engine.Dump(ctx, src, &reusedDump); err != nil {
			t.Fatal(err)
		}
		probe := engine.New()
		if err := engine.Restore(ctx, probe, bytes.NewReader(reusedDump.Bytes())); err != nil {
			t.Fatal(err)
		}
		probeView := probe.CatalogRead()
		probeClass := segGiSTClass(t, probeView, "gist_seg_ops")
		probeExt := probeView.MustExtension(probeClass.Extension)
		probeObjects := make([]catalog.Descriptor, 0, len(probeExt.Members)+3)
		for _, a := range probeExt.Members {
			probeObjects = append(probeObjects, probeView.Get(a))
		}
		probeFamily, ok := probeView.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: probeClass.Family})
		if !ok {
			t.Fatal("missing uncollided reused family")
		}
		probeObjects = append(probeObjects, probeFamily, gistCopyRelation(t, probe, "seg_reused"), gistCopyRelation(t, probe, "seg_reused_i"))

		dst := engine.New()
		dstTemp := enginetest.StartSession(t, dst, nil)
		_, dstOccupied := occupySegGiSTReplayOIDs(t, dst, dstTemp, probeObjects)
		if err := engine.Restore(ctx, dst, bytes.NewReader(reusedDump.Bytes())); err != nil {
			t.Fatal(err)
		}
		dstSnap := captureSegGiST(dst, gistCopyRelation(t, dst, "seg_reused").Address(), gistCopyRelation(t, dst, "seg_reused_i").Address())
		assertSegGiSTMembership(t, dstSnap, map[int64]sqltype.SegDatum{1: segGiSTMarked, 2: {}})
		dstClass := segGiSTClass(t, dstSnap.view, "gist_seg_ops")
		dstExt := dstSnap.view.MustExtension(dstClass.Extension)
		dstFamily, ok := dstSnap.view.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: dstClass.Family})
		if !ok || dstFamily.Origin != nil || dstFamily.Extension != (ids.ObjectAddress{}) ||
			slices.Contains(dstExt.Members, dstFamily.Address()) || slices.Contains(dstExt.Installation.Members, dstFamily.Address()) ||
			len(dstExt.Installation.Members) != 25 || len(dstExt.Installation.Declarations) != 25 || len(dstExt.Members) != 26 ||
			len(dstExt.Installation.FamilyMembers) != 13 || dstClass.Origin.Declaration != 24 || dstOccupied[dstClass.Address().ObjectID] || dstOccupied[dstFamily.Address().ObjectID] {
			t.Fatal("reused-family TEMP-collision remint lost 25-shape or originless family", dstExt, dstClass, dstFamily)
		}
		for _, slot := range []int{0, 19, 20, 21, 22, 23, 24} {
			origin := catalog.DescriptorOrigin(dstSnap.view.Get(dstExt.Installation.Members[slot]))
			if !origin.Valid(dstExt.Installation.Members[slot]) || origin.Installation != dstExt.Installation {
				t.Fatalf("slot %d did not share the reminted destination installation", slot)
			}
		}
		if fetch, ok := dstSnap.view.FamilySupport(dstFamily.Address().ObjectID, 600, 600, 9); !ok || fetch.Function != 3282 || fetch.InternalOwner != (ids.ObjectAddress{}) || fetch.CatalogVisible {
			t.Fatalf("loose support row did not survive remint: %+v (%v)", fetch, ok)
		}
		if _, exists := dstSnap.view.FamilyOperator(dstFamily.Address().ObjectID, dstClass.InputType, dstClass.InputType, 3, 's'); exists {
			t.Fatal("dropped loose strategy 3 resurrected after remint")
		}
		if added, exists := dstSnap.view.FamilyOperator(dstFamily.Address().ObjectID, dstClass.InputType, dstClass.InputType, 9, 's'); !exists || added.Operator != dstExt.Installation.Members[16].ObjectID {
			t.Fatalf("added loose strategy 9 lost after remint: %+v (%v)", added, exists)
		}
		storedKey := dstSnap.idx.SQLIndex.Keys[0].Class
		if storedKey.IndexAuthority() == nil || storedKey.IndexAuthority() != dstExt.Installation.IndexAuthority() ||
			storedKey.IndexAuthority() == probeExt.Installation.IndexAuthority() {
			t.Fatal("reused-family reminted index did not carry destination installation authority")
		}
		if bound, err := routine.BindClassSupport(dstSnap.view, storedKey); err != nil || !bound.SameIdentity(storedKey) {
			t.Fatal("reused-family destination stored class did not bind", bound, err)
		}
		forged := sqltype.NewIndexClass(sqltype.IndexClassDefinition{
			OID: storedKey.OID(), Method: storedKey.MethodOID(), Family: storedKey.FamilyOID(), Input: storedKey.InputOID(),
			Storage: storedKey.StorageOID(), Name: storedKey.Name, FamilyName: storedKey.Family, Authority: probeExt.Installation.IndexAuthority(), GiST: true,
		})
		if _, err := routine.BindClassSupport(dstSnap.view, forged); err == nil {
			t.Fatal("reused-family destination admitted pre-remint authority token")
		}
		enginetest.LockEmpty(t, src)
		enginetest.LockEmpty(t, probe)
		enginetest.LockEmpty(t, dst)
	})
}
