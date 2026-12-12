package enginetests_test

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

type intarrayGiSTRestoreGraph struct {
	installation *catalog.Installation
	storage      *sqltype.Descriptor
	objects      []catalog.Descriptor
}

func intarrayGiSTRestoredGraph(t *testing.T, v catalog.Read, rangeIdx, bigIdx *catalog.Relation) intarrayGiSTRestoreGraph {
	t.Helper()
	rangeClass := intarrayGiSTClass(t, v, intarrayGiSTRangeClass)
	bigClass := intarrayGiSTClass(t, v, intarrayGiSTBigClass)
	ext, ok := v.Extension(rangeClass.Extension)
	if !ok || ext.Name() != "intarray" || ext.Version != "1.5" || ext.TargetNamespace != rangeClass.Namespace() ||
		ext.Installation != rangeClass.Origin.Installation || ext.Installation != bigClass.Origin.Installation {
		t.Fatal("classes are not linked to the destination installation", ext)
	}
	graph := intarrayGiSTRestoreGraph{installation: ext.Installation}
	add := func(d catalog.Descriptor) {
		t.Helper()
		origin := catalog.DescriptorOrigin(d)
		if !origin.Valid(d.Address()) || origin.Installation != ext.Installation || catalog.ExtensionMembership(d) != ext.Address() ||
			d.Namespace() != ext.TargetNamespace || v.Get(d.Address()) != d || !slices.Contains(ext.Members, d.Address()) {
			t.Fatal("object lost live installed authority", d)
		}
		graph.objects = append(graph.objects, d)
	}
	keyType, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: bigClass.StorageType})
	if !ok || !keyType.SQLType.IsIntbigGkey() || keyType.Name() != "intbig_gkey" {
		t.Fatal("signature class lost the current installed storage type", keyType)
	}
	graph.storage = keyType.SQLType
	add(keyType)
	qType, ok := v.Type(ext.Installation.Members[0])
	if !ok || !qType.SQLType.IsQueryInt() {
		t.Fatal("missing current installed query_int", qType)
	}
	add(qType)
	for _, tc := range []struct {
		class  *catalog.OperatorClass
		index  *catalog.Relation
		prefix string
		stored ids.OID
		option catalog.IndexClassOptions
	}{
		{rangeClass, rangeIdx, "g_int_", 1007, catalog.IndexClassOptions{}},
		{bigClass, bigIdx, "g_intbig_", bigClass.StorageType, catalog.IndexClassOptions{Name: "siglen", Value: 26, Text: "0032"}},
	} {
		add(tc.class)
		family, ok := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: tc.class.Family})
		if !ok || family.Method != 783 || family.Name() != tc.class.Name() {
			t.Fatal("missing current family", family)
		}
		add(family)
		key := tc.index.SQLIndex.Keys[0]
		if key.Class.OID() != uint32(tc.class.Address().ObjectID) || key.Class.FamilyOID() != uint32(tc.class.Family) ||
			key.Class.StorageOID() != uint32(tc.class.StorageType) || key.ExplicitClass != (tc.class == bigClass) || key.ClassOptions != tc.option {
			t.Fatal("replay lost the class, storage or captured option", key)
		}
		if _, err := routine.BindClassSupport(v, key.Class); err != nil {
			t.Fatal("published key lacks current class support", err)
		}
		for _, slot := range []struct {
			num    int16
			suffix string
			args   catalog.ProcedureSignature
			result ids.OID
		}{
			{1, "consistent", "2281,1007,21,26,2281", 16},
			// The dynamic signature key occurs only in union's result, not its formals.
			{2, "union", "2281,2281", tc.stored},
			{3, "compress", "2281", 2281},
			{4, "decompress", "2281", 2281},
			{5, "penalty", "2281,2281,2281", 2281},
			{6, "picksplit", "2281,2281", 2281},
			{7, "same", catalog.ProcedureSignature(fmt.Sprintf("%d,%d,2281", tc.stored, tc.stored)), 2281},
			{10, "options", "2281", 2278},
		} {
			member, ok := v.FamilySupport(tc.class.Family, 1007, 1007, slot.num)
			if !ok || member.Family != tc.class.Family || member.Left != 1007 || member.Right != 1007 || member.Number != slot.num || !member.CatalogVisible {
				t.Fatal("lost current support row", slot, member)
			}
			proc, ok := v.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function})
			if !ok || proc.Name() != tc.prefix+slot.suffix || proc.Signature != slot.args || proc.Result != slot.result {
				t.Fatal("lost remapped support signature", slot, proc)
			}
			graph.objects = append(graph.objects, member)
			add(proc)
		}
		for _, s := range []struct {
			num         int16
			left, right ids.OID
			operator    string
		}{
			{3, 1007, 1007, "&&"}, {6, 2277, 2277, "="}, {7, 1007, 1007, "@>"}, {20, 1007, qType.Address().ObjectID, "@@"},
		} {
			member, ok := v.FamilyOperator(tc.class.Family, s.left, s.right, s.num, 's')
			if !ok || member.Method != 783 || member.Family != tc.class.Family || member.Left != s.left || member.Right != s.right || member.Number != s.num {
				t.Fatal("lost remapped strategy", s, member)
			}
			op, ok := v.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator})
			if !ok || op.Name() != s.operator || op.Left != s.left || op.Right != s.right || op.Result != 16 {
				t.Fatal("lost remapped strategy operator", s, op)
			}
			graph.objects = append(graph.objects, member)
			if s.num == 6 {
				if member.Operator != 1070 {
					t.Fatal("replay reminted pinned equality", op)
				}
			} else {
				add(op)
			}
		}
	}
	return graph
}

func intarrayGiSTIndependentRestore(t *testing.T, before, after intarrayGiSTRestoreGraph, occupied map[ids.OID]bool) {
	t.Helper()
	if before.installation == after.installation || before.storage == after.storage || len(before.objects) != len(after.objects) {
		t.Fatal("restore grafted the source recipe or storage authority")
	}
	for i, old := range before.objects {
		next := after.objects[i]
		if old == next || old.Kind() != next.Kind() || occupied[next.Address().ObjectID] {
			t.Fatal("restore failed to acquire a destination role", old, next)
		}
		if origin := catalog.DescriptorOrigin(old); origin != nil && catalog.DescriptorOrigin(next).Declaration != origin.Declaration {
			t.Fatal("restore changed an installed declaration slot", origin, next)
		}
	}
}

func TestIntarrayGiSTRestoreMembership(t *testing.T) {
	ctx := t.Context()
	source := engine.New()
	intarrayGiSTSetup(t, source)
	wide := intarrayGiSTArray(200)
	for _, q := range []string{
		"CREATE TABLE ia_restore_range(id integer, a integer[])",
		"CREATE TABLE ia_restore_big(id integer, a integer[])",
		"INSERT INTO ia_restore_range VALUES(1,'{8}'),(2,'{9}'),(3,NULL),(4,'[0:2]={2,1,2}')",
		"INSERT INTO ia_restore_big VALUES(1,'" + wide + "'),(2,'{}'),(3,NULL),(4,'{{9,1},{1,9}}')",
		"CREATE INDEX ia_restore_range_i ON ia_restore_range USING gist(a)",
		"CREATE INDEX ia_restore_big_i ON ia_restore_big USING gist(a ia_root.gist__intbig_ops(siglen='0032'))",
		"UPDATE ia_restore_range SET a='[0:2]={2,1,2}' WHERE id=1",
		"DELETE FROM ia_restore_range WHERE id=2",
		"UPDATE ia_restore_big SET a='{{9,1},{1,9}}' WHERE id=4",
	} {
		enginetest.Run(t, source, q)
	}
	rangeWant := map[int64]string{1: "[0:2]={2,1,2}", 3: "", 4: "[0:2]={2,1,2}"}
	bigWant := map[int64]string{1: wide, 2: "{}", 3: "", 4: "{{9,1},{1,9}}"}
	getRelations := func(e *core.Engine) (rangeParent, rangeIdx, bigParent, bigIdx *catalog.Relation) {
		return gistCopyRelation(t, e, "ia_restore_range"), gistCopyRelation(t, e, "ia_restore_range_i"),
			gistCopyRelation(t, e, "ia_restore_big"), gistCopyRelation(t, e, "ia_restore_big_i")
	}
	sp, si, sbp, sbi := getRelations(source)
	beforeView := source.CatalogRead()
	beforeGraph := intarrayGiSTRestoredGraph(t, beforeView, si, sbi)
	beforeRange, _ := intarrayGiSTMembership(t, source, sp, si, intarrayGiSTRangeClass, rangeWant)
	beforeBig, _ := intarrayGiSTMembership(t, source, sbp, sbi, intarrayGiSTBigClass, bigWant)
	defer cubeGiSTHoldRoot(t, beforeRange.root)()
	defer cubeGiSTHoldRoot(t, beforeBig.root)()
	var dump bytes.Buffer
	if err := engine.Dump(ctx, source, &dump); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(dump.Bytes(), []byte("siglen='0032'")) || bytes.Contains(dump.Bytes(), []byte("numranges=")) {
		t.Fatal("dump changed explicit text or synthesized an implicit option")
	}
	if err := engine.Reset(ctx, source); err != nil {
		t.Fatal(err)
	}
	reset := source.CatalogRead()
	if reset.Get(si.Address()) != nil || reset.Get(sbi.Address()) != nil || reset.Epoch() == beforeView.Epoch() {
		t.Fatal("reset retained predecessor index descriptors")
	}
	row, version := source.Storage.RowFrontier(), source.Storage.VersionFrontier()
	if err := engine.Restore(ctx, source, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	rp, ri, rbp, rbi := getRelations(source)
	replayView := source.CatalogRead()
	replayGraph := intarrayGiSTRestoredGraph(t, replayView, ri, rbi)
	replayRange, rEntries := intarrayGiSTMembership(t, source, rp, ri, intarrayGiSTRangeClass, rangeWant)
	replayBig, bEntries := intarrayGiSTMembership(t, source, rbp, rbi, intarrayGiSTBigClass, bigWant)
	intarrayGiSTIndependentRestore(t, beforeGraph, replayGraph, nil)
	cubeGiSTNewPublication(t, beforeRange, replayRange, rEntries, row, version)
	cubeGiSTNewPublication(t, beforeBig, replayBig, bEntries, row, version)
	defer cubeGiSTHoldRoot(t, replayRange.root)()
	defer cubeGiSTHoldRoot(t, replayBig.root)()
	if replayView.Epoch() == reset.Epoch() || replayView.CatalogOwner() != beforeView.CatalogOwner() {
		t.Fatal("same-engine restore did not publish a new catalog generation")
	}

	target := engine.New()
	temp := enginetest.StartSession(t, target, nil)
	enginetest.SessionSQL(t, temp, "CREATE TEMP TABLE ia_retained(id integer, p point)")
	enginetest.SessionSQL(t, temp, "CREATE INDEX ia_retained_i ON ia_retained USING gist(p)")
	enginetest.SessionSQL(t, temp, "INSERT INTO ia_retained VALUES(73,'(7,3)')")
	retainedView := target.CatalogRead()
	retainedParent := retainedView.MustRelation(retainedView.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: temp.TemporaryNamespace, Name: "ia_retained"}))
	retainedIdx := gistCopyIndex(t, target, retainedParent)
	point := "(7,3)"
	retainedWant := map[int64]*string{73: &point}
	retained := gistCopyMembership(t, target, retainedParent, retainedIdx, retainedWant)
	defer cubeGiSTHoldRoot(t, retained)()

	// Reuse allocation through real retained local TEMP objects. Confirm the
	// fixture creates a collision at the actual input OID of every dynamic role.
	roles := append(slices.Clone(replayGraph.objects), rp, ri, rbp, rbi)
	var maximum ids.OID
	for _, d := range roles {
		maximum = max(maximum, d.Address().ObjectID)
	}
	occupied := make(map[ids.OID]bool)
	capture := func() (last ids.OID) {
		for a, d := range target.CatalogRead().Descriptors() {
			if a == temp.TemporaryNamespace || d.Namespace() == temp.TemporaryNamespace {
				occupied[a.ObjectID] = true
				last = max(last, a.ObjectID)
			}
		}
		return last
	}
	last := capture()
	for i := 0; last < maximum; i++ {
		enginetest.SessionSQL(t, temp, fmt.Sprintf("CREATE TEMP TABLE ia_pad_%d(v integer)", i))
		next := capture()
		if next <= last {
			t.Fatal("temporary allocation made no progress")
		}
		last = next
	}
	for _, d := range roles {
		if !occupied[d.Address().ObjectID] {
			t.Fatal("fixture did not occupy the replay OID", d.Name(), d.Address())
		}
	}
	enginetest.Run(t, target, "CREATE TABLE ia_previous(id integer, p point)")
	enginetest.Run(t, target, "CREATE INDEX ia_previous_i ON ia_previous USING gist(p)")
	enginetest.Run(t, target, "INSERT INTO ia_previous VALUES(1,'(7,3)')")
	prevParent, prevIdx := gistCopyRelation(t, target, "ia_previous"), gistCopyRelation(t, target, "ia_previous_i")
	predecessor := gistCopyMembership(t, target, prevParent, prevIdx, map[int64]*string{1: &point})
	defer cubeGiSTHoldRoot(t, predecessor)()
	row, version = target.Storage.RowFrontier(), target.Storage.VersionFrontier()
	if err := engine.Restore(ctx, target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	dp, di, dbp, dbi := getRelations(target)
	dest := target.CatalogRead()
	destGraph := intarrayGiSTRestoredGraph(t, dest, di, dbi)
	if dest.CatalogOwner() == replayView.CatalogOwner() || destGraph.storage.ID() == replayGraph.storage.ID() ||
		occupied[dp.Address().ObjectID] || occupied[di.Address().ObjectID] || occupied[dbp.Address().ObjectID] || occupied[dbi.Address().ObjectID] {
		t.Fatal("target did not remint displaced class storage and relation identities")
	}
	if _, err := routine.BindClassSupport(dest, rbi.SQLIndex.Keys[0].Class); err == nil {
		t.Fatal("destination admitted the displaced source class capture")
	}
	intarrayGiSTIndependentRestore(t, replayGraph, destGraph, occupied)
	destRange, dEntries := intarrayGiSTMembership(t, target, dp, di, intarrayGiSTRangeClass, rangeWant)
	destBig, dBigEntries := intarrayGiSTMembership(t, target, dbp, dbi, intarrayGiSTBigClass, bigWant)
	cubeGiSTNewPublication(t, replayRange, destRange, dEntries, row, version)
	cubeGiSTNewPublication(t, replayBig, destBig, dBigEntries, row, version)
	defer cubeGiSTHoldRoot(t, destRange.root)()
	defer cubeGiSTHoldRoot(t, destBig.root)()
	if destRange.root == predecessor || destBig.root == predecessor || destRange.root == retained || destBig.root == retained {
		t.Fatal("restore cloned predecessor root authority")
	}

	bad := append(slices.Clone(dump.Bytes()), ("\nINSERT INTO public.ia_restore_range VALUES(9,'" + wide + "');")...)
	row, version = target.Storage.RowFrontier(), target.Storage.VersionFrontier()
	intarrayGiSTError(t, engine.Restore(ctx, target, bytes.NewReader(bad)), "54000", intarrayGiSTTooBig(199, 200))
	if target.CatalogRead().State() != dest.State() || target.Storage.RowFrontier() != row || target.Storage.VersionFrontier() != version {
		t.Fatal("failed replay advanced the destination catalog or allocator frontiers")
	}
	if current, _ := intarrayGiSTMembership(t, target, dp, di, intarrayGiSTRangeClass, rangeWant); current != destRange {
		t.Fatal("failed replay replaced the destination range heap/root")
	}
	if current, _ := intarrayGiSTMembership(t, target, dbp, dbi, intarrayGiSTBigClass, bigWant); current != destBig {
		t.Fatal("failed replay replaced the destination signature heap/root")
	}
	for _, q := range []string{
		"UPDATE ia_restore_range SET a='{7,7}' WHERE id=1",
		"DELETE FROM ia_restore_range WHERE id=4",
		"INSERT INTO ia_restore_range VALUES(5,'{2,1,2}')",
		"INSERT INTO ia_restore_big VALUES(5,'" + wide + "')",
	} {
		enginetest.Run(t, target, q)
	}
	intarrayGiSTMembership(t, target, dp, di, intarrayGiSTRangeClass, map[int64]string{1: "{7,7}", 3: "", 5: "{2,1,2}"})
	intarrayGiSTMembership(t, target, dbp, dbi, intarrayGiSTBigClass, map[int64]string{1: wide, 2: "{}", 3: "", 4: "{{9,1},{1,9}}", 5: wide})
	if current, _ := intarrayGiSTMembership(t, source, rp, ri, intarrayGiSTRangeClass, rangeWant); current != replayRange {
		t.Fatal("destination writes replaced the source publication")
	}
	if current, _ := intarrayGiSTMembership(t, source, rbp, rbi, intarrayGiSTBigClass, bigWant); current != replayBig {
		t.Fatal("destination writes replaced the source signature publication")
	}
	if gistCopyMembership(t, target, retainedParent, retainedIdx, retainedWant) != retained {
		t.Fatal("restore or destination writes replaced the actual retained TEMP root")
	}
	enginetest.LockEmpty(t, source)
	enginetest.LockEmpty(t, target)
}
