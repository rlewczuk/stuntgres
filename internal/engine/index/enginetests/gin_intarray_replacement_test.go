package enginetests_test

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/marker"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestIntarrayGINReplacement(t *testing.T) {
	t.Run("presentation_and_import", testIntarrayGINPresentationAndImport)
	t.Run("reused_family", testIntarrayGINReusedFamilyReplay)
	t.Run("legacy_owner_replay", testIntarrayGINLegacyOwnerReplay)
	t.Run("retired_callback_and_detached_move", testIntarrayGINRetiredCallbackAndDetachedMove)
}

func testIntarrayGINPresentationAndImport(t *testing.T) {
	ctx := t.Context()
	source := engine.New()
	// Keep early extension OIDs above the destination's real TEMP bootstrap.
	for i := range 8 {
		enginetest.Run(t, source, fmt.Sprintf("CREATE SCHEMA gin_transport_pad_%d", i))
	}
	for _, q := range []string{
		"CREATE EXTENSION intarray",
		"CREATE SCHEMA gin_transport_dest",
		"CREATE TABLE gin_transport_rows(id integer,a integer[])",
		"INSERT INTO gin_transport_rows VALUES (1,'{2,2}'),(2,'{}'),(3,NULL)",
		"CREATE INDEX gin_transport_i ON gin_transport_rows USING gin(a public.gin__int_ops) WITH (gin_pending_list_limit=64)",
		"INSERT INTO gin_transport_rows VALUES (4,'{3}'),(5,'{NULL,2}')",
		"CREATE TABLE gin_owner_extra (id integer)",
		"ALTER EXTENSION intarray ADD TABLE gin_owner_extra",
	} {
		enginetest.Run(t, source, q)
	}
	before := source.CatalogRead()
	originalIndex, original := ginInstalledRoot(t, source, "gin_transport_i")
	originalPayload := ginCopyPayload(original.Gin)
	originalClass := originalIndex.SQLIndex.Keys[0].Class
	originalQuery := ginInput(t, originalClass.GinIntarrayQueryType(), "!2")
	assertIntarrayTransportProbe(t, source, before, originalIndex, original, originalQuery, 2, 4)
	if len(original.Gin.Columns[0].Tokens) == 0 || storage.GinPendingIncidences(original.Gin) == 0 {
		t.Fatal("fixture has no real main/pending split")
	}

	enginetest.Run(t, source, "ALTER EXTENSION intarray SET SCHEMA gin_transport_dest")
	movedView := source.CatalogRead()
	movedIndex, moved := ginInstalledRoot(t, source, "gin_transport_i")
	compoundSharedPresentation(t, original, moved)
	movedClass := movedIndex.SQLIndex.Keys[0].Class
	if !index.ConstructionMatches(moved, movedIndex) || !originalClass.SameIdentity(movedClass) ||
		originalClass.Support(3).Authority != movedClass.Support(3).Authority ||
		originalClass.Support(3).RoutineRevision == movedClass.Support(3).RoutineRevision ||
		originalClass.Search(5).OperatorRevision == movedClass.Search(5).OperatorRevision ||
		originalClass.Search(5).RoutineRevision == movedClass.Search(5).RoutineRevision {
		t.Fatal("relocation did not retain installation while refreshing its captures")
	}
	movedQuery := ginInput(t, movedClass.GinIntarrayQueryType(), "!2")
	assertIntarrayTransportProbe(t, source, movedView, movedIndex, moved, movedQuery, 2, 4)
	assertIntarrayForeignProbe(t, moved, movedView, originalQuery)
	assertIntarrayForeignProbe(t, original, before, movedQuery)
	if _, err := routine.BindClassSupport(movedView, originalClass); err == nil {
		t.Fatal("detached predecessor capture entered relocated catalog")
	}

	enginetest.Run(t, source, "ALTER TYPE gin_transport_dest.query_int RENAME TO gin_transport_query")
	renamedView := source.CatalogRead()
	renamedIndex, renamed := ginInstalledRoot(t, source, "gin_transport_i")
	compoundSharedPresentation(t, moved, renamed)
	renamedClass := renamedIndex.SQLIndex.Keys[0].Class
	if !index.ConstructionMatches(renamed, renamedIndex) ||
		renamedClass.GinIntarrayQueryType() == movedClass.GinIntarrayQueryType() || renamedClass.Support(3) != movedClass.Support(3) || renamedClass.Search(5) != movedClass.Search(5) {
		t.Fatal("a type-only rename failed to refresh just the query generation")
	}
	assertIntarrayForeignProbe(t, renamed, renamedView, movedQuery)
	assertIntarrayForeignProbe(t, moved, movedView, ginInput(t, renamedClass.GinIntarrayQueryType(), "!2"))
	for _, q := range []string{
		"ALTER OPERATOR CLASS gin_transport_dest.gin__int_ops USING gin RENAME TO gin_transport_class",
		"ALTER OPERATOR FAMILY gin_transport_dest.gin__int_ops USING gin RENAME TO gin_transport_family",
	} {
		_, old := ginInstalledRoot(t, source, "gin_transport_i")
		enginetest.Run(t, source, q)
		currentIndex, current := ginInstalledRoot(t, source, "gin_transport_i")
		compoundSharedPresentation(t, old, current)
		if !index.ConstructionMatches(current, currentIndex) {
			t.Fatal("class/family presentation lost construction lineage")
		}
	}
	enginetest.Run(t, source, "INSERT INTO gin_transport_rows VALUES (6,'{4}')")
	sourceView := source.CatalogRead()
	sourceIndex, sourceRoot := ginInstalledRoot(t, source, "gin_transport_i")
	sourceClass := sourceIndex.SQLIndex.Keys[0].Class
	sourceQuery := ginInput(t, sourceClass.GinIntarrayQueryType(), "!2")
	assertIntarrayTransportProbe(t, source, sourceView, sourceIndex, sourceRoot, sourceQuery, 2, 4, 6)
	assertIntarrayTransportProbe(t, source, before, originalIndex, original, originalQuery, 2, 4)
	if !reflect.DeepEqual(original.Gin, originalPayload) {
		t.Fatal("presentation or live DML mutated the captured predecessor")
	}
	assertIntarrayForgedPresentation(t, source, sourceView, sourceIndex, sourceRoot)

	target := engine.New()
	temp := enginetest.StartSession(t, target, nil)
	enginetest.SessionSQL(t, temp, "CREATE TEMP TABLE gin_transport_kept (id integer)")
	enginetest.SessionSQL(t, temp, "INSERT INTO gin_transport_kept VALUES (0),(1),(2),(3),(4),(5),(6),(7)")
	sourceExt := intarrayTransportExtension(sourceView)
	addresses := []ids.ObjectAddress{
		sourceExt.Address(), sourceExt.Installation.Members[0], sourceExt.Installation.Members[extension.IntarrayGINClassSlot],
		sourceExt.Installation.Members[extension.IntarrayGINFamilySlot], sourceIndex.SQLIndex.Parent, sourceIndex.Address(),
	}
	for slot := 3; slot <= 4; slot++ {
		support := sourceClass.Support(slot)
		addresses = append(addresses, ids.ObjectAddress{ClassID: ids.AccessMethodProcedureClassID, ObjectID: ids.OID(support.Member)},
			ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(support.Routine)})
	}
	search := sourceClass.Search(5)
	addresses = append(addresses, ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: ids.OID(search.Member)},
		ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: ids.OID(search.Operator)},
		ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(search.Routine)})
	slices.SortFunc(addresses, func(a, b ids.ObjectAddress) int { return cmp.Compare(a.ObjectID, b.ObjectID) })
	kept := make([]catalog.Descriptor, 0, len(addresses))
	for _, a := range addresses {
		target.Mu.Lock()
		next := target.Catalog.NextOID()
		if next <= a.ObjectID {
			// Skip unrelated allocations; the collision itself is an ordinary SQL object.
			target.Catalog.InstallOIDFrontierLocked(a.ObjectID)
		}
		target.Mu.Unlock()
		if next > a.ObjectID {
			t.Fatalf("TEMP fixture crossed intended OID %d at %d", a.ObjectID, next)
		}
		name := fmt.Sprintf("gin_transport_kept_%d", a.ObjectID)
		enginetest.SessionSQL(t, temp, "CREATE TEMP SEQUENCE pg_temp."+name)
		view := target.CatalogRead()
		address := view.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: temp.TemporaryNamespace, Name: name})
		if address.ObjectID != a.ObjectID {
			t.Fatalf("TEMP object did not collide numerically: %v at %v", a, address)
		}
		kept = append(kept, view.Get(address))
	}
	if _, err := target.ReplaceCatalog(ctx, source, sourceView); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	idx, root := ginInstalledRoot(t, target, "gin_transport_i")
	if source.CatalogRead().State() != sourceView.State() || source.Storage.IndexRoots[sourceIndex.Address()] != sourceRoot ||
		sourceRoot.Gin == root.Gin || sourceRoot.Construction == root.Construction || !index.ConstructionMatches(root, idx) ||
		len(root.Gin.Columns[0].Tokens) == 0 || storage.GinPendingIncidences(root.Gin) == 0 ||
		root.Entries[0].Row == sourceRoot.Entries[0].Row || root.Entries[0].Version == sourceRoot.Entries[0].Version {
		t.Fatal("replacement did not rebuild both portions or mutated the source")
	}
	for _, d := range kept {
		if view.Get(d.Address()) != d {
			t.Fatal("replacement reallocated an actual retained TEMP descriptor", d.Address())
		}
	}
	for _, address := range addresses {
		if d := view.Get(address); d != nil && !slices.Contains(kept, d) {
			t.Fatal("imported descriptor still occupies the collision address", address)
		}
	}
	assertIntarrayImportedCapture(t, view, idx, root, sourceView, sourceIndex, true)
	assertIntarrayTransportProbe(t, target, view, idx, root, ginInput(t, idx.SQLIndex.Keys[0].Class.GinIntarrayQueryType(), "!2"), 2, 4, 6)
	assertIntarrayForeignProbe(t, root, view, sourceQuery)

	// The destination's independently captured TEMP index cannot borrow the
	// source's lookalike persistent installation, even on replacement failure.
	enginetest.SessionSQL(t, temp, "CREATE TEMP TABLE gin_transport_guard (a integer[])")
	enginetest.SessionSQL(t, temp, "INSERT INTO gin_transport_guard VALUES ('{1}')")
	enginetest.SessionSQL(t, temp, "CREATE INDEX gin_transport_guard_i ON gin_transport_guard USING gin(a gin_transport_dest.gin_transport_class)")
	guard := ginTemporaryIndex(t, target, temp, "gin_transport_guard")
	guardRoot, guarded := target.Storage.IndexRoots[guard.Address()], target.CatalogRead()
	if _, err := target.ReplaceCatalog(ctx, source, sourceView); err == nil || target.CatalogRead().State() != guarded.State() ||
		target.Storage.IndexRoots[guard.Address()] != guardRoot || target.Storage.IndexRoots[idx.Address()] != root {
		t.Fatal("foreign callback authority entered retained TEMP or partly published", err)
	}
	enginetest.SessionSQL(t, temp, "INSERT INTO gin_transport_guard VALUES ('{}')")
	ginAssertOwners(t, target.Storage.IndexRoots[guard.Address()], target.Storage.Relations[guard.SQLIndex.Parent])

	var dump bytes.Buffer
	if err := engine.Dump(ctx, source, &dump); err != nil {
		t.Fatal(err)
	}
	restored := engine.New()
	if err := engine.Restore(ctx, restored, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	restoredView := restored.CatalogRead()
	restoredIndex, restoredRoot := ginInstalledRoot(t, restored, "gin_transport_i")
	assertIntarrayImportedCapture(t, restoredView, restoredIndex, restoredRoot, sourceView, sourceIndex, false)
	assertIntarrayOwnerMarkerRejection(t, restored, dump.String(), restoredIndex, restoredRoot)
	if restoredRoot == sourceRoot || restoredRoot.Gin == sourceRoot.Gin ||
		len(restoredRoot.Gin.Columns[0].Tokens) == 0 || storage.GinPendingIncidences(restoredRoot.Gin) == 0 {
		t.Fatal("native Restore shared the source root or lost the real split")
	}
	assertIntarrayTransportProbe(t, restored, restoredView, restoredIndex, restoredRoot,
		ginInput(t, restoredIndex.SQLIndex.Keys[0].Class.GinIntarrayQueryType(), "!2"), 2, 4, 6)
	assertIntarrayForeignProbe(t, restoredRoot, restoredView, sourceQuery)
	enginetest.Run(t, restored, "CREATE EXTENSION amcheck")
	enginetest.Run(t, restored, "SELECT gin_index_check('gin_transport_i')")
	enginetest.Run(t, restored, "INSERT INTO gin_transport_rows VALUES (7,'{}')")
	enginetest.Run(t, restored, "SELECT gin_clean_pending_list('gin_transport_i')")
	_, clean := ginInstalledRoot(t, restored, "gin_transport_i")
	if clean == restoredRoot || storage.GinPendingIncidences(clean.Gin) != 0 {
		t.Fatal("restored owner could not clean pending postings")
	}
	enginetest.Run(t, restored, "REINDEX INDEX gin_transport_i")
	finalIndex, rebuilt := ginInstalledRoot(t, restored, "gin_transport_i")
	if rebuilt == clean || !index.ConstructionMatches(rebuilt, finalIndex) {
		t.Fatal("restored owner could not rebuild its index")
	}
	assertIntarrayTransportProbe(t, restored, restored.CatalogRead(), finalIndex, rebuilt,
		ginInput(t, finalIndex.SQLIndex.Keys[0].Class.GinIntarrayQueryType(), "!2"), 2, 4, 6, 7)
}

func intarrayTransportExtension(view catalog.Read) *catalog.Extension {
	return view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"}))
}

func intarrayTransportInput(t *testing.T, view catalog.Read) sqltype.InputEnvironment {
	return sqltype.InputEnvironment{IndexSupport: &exec.Context{
		EvalStatement: exec.EvalStatement{Context: t.Context(), Catalog: view},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
	}}
}

func assertIntarrayTransportProbe(t *testing.T, e *core.Engine, view catalog.Read, idx *catalog.Relation, root *storage.IndexRoot, query sqltype.Value, want ...int64) {
	t.Helper()
	postings, recheck, err := index.GinIntarrayCandidates(t.Context(), root.Gin, 0, 20, query, intarrayTransportInput(t, view))
	if err != nil || recheck || !slices.Equal(ginPostingID(t, e, idx, postings), want) {
		t.Fatalf("exact owned Boolean probe: %v, recheck %t, err %v; want rows %v", postings, recheck, err, want)
	}
}

func assertIntarrayForeignProbe(t *testing.T, root *storage.IndexRoot, view catalog.Read, query sqltype.Value) {
	t.Helper()
	if postings, recheck, err := index.GinIntarrayCandidates(t.Context(), root.Gin, 0, 20, query, intarrayTransportInput(t, view)); err == nil || postings != nil || recheck {
		t.Fatal("root admitted a foreign query_int generation", postings, recheck, err)
	}
}

func assertIntarrayForgedPresentation(t *testing.T, e *core.Engine, view catalog.Read, idx *catalog.Relation, root *storage.IndexRoot) {
	t.Helper()
	key := idx.SQLIndex.Keys[0].Class
	t.Run("forged_helper_operator_codec", func(t *testing.T) {
		search := key.Search(5)
		proc := *view.Get(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(search.Routine)}).(*catalog.Procedure)
		helper := *view.Get(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(key.Support(3).Routine)}).(*catalog.Procedure)
		op := *view.Get(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: ids.OID(search.Operator)}).(*catalog.Operator)
		proc.ObjectRevision++
		helper.ObjectRevision++
		op.ObjectRevision++
		query := *view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(key.GinIntarrayQueryType().ID())})
		query.ObjectRevision++
		var err error
		query.SQLType, err = sqltype.QueryInt(query.SQLType.ID(), query.Name(), query.SQLType.SQLName())
		if err != nil {
			t.Fatal(err)
		}
		for _, replacement := range []catalog.Descriptor{&proc, &helper, &op, &query} {
			candidate := catalog.CloneState(view.State())
			candidate.SetDescriptor(replacement.Address(), replacement)
			if replacement == &query {
				array := *view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(query.Array)})
				array.SQLType = sqltype.LookupArray(array.SQLType.ID(), array.Name(), query.SQLType)
				candidate.SetDescriptor(array.Address(), &array)
			}
			updates, err := index.CaptureGinPresentationKeys(t.Context(), view, view.WithState(candidate))
			if err == nil || updates != nil || e.CatalogRead().State() != view.State() || e.Storage.IndexRoots[idx.Address()] != root {
				t.Fatal("private stage laundered a same-identity substituted generation", replacement.Address(), err)
			}
		}
	})
}

func assertIntarrayImportedCapture(t *testing.T, view catalog.Read, idx *catalog.Relation, root *storage.IndexRoot, prior catalog.Read, oldIdx *catalog.Relation, collision bool) {
	t.Helper()
	c, old := idx.SQLIndex.Keys[0].Class, oldIdx.SQLIndex.Keys[0].Class
	ext, previous := intarrayTransportExtension(view), intarrayTransportExtension(prior)
	class, ok := view.OperatorClass(ids.OID(c.OID()))
	if !ok || class.Origin.Installation != ext.Installation || ext.Installation == previous.Installation ||
		c.GinIntarrayQueryType() == old.GinIntarrayQueryType() || c.Support(3).Authority == old.Support(3).Authority {
		t.Fatal("imported class or codec borrowed source authority")
	}
	if bound, err := routine.BindClassSupport(view, c); err != nil || bound != c {
		t.Fatal("import did not publish a genuine live class capture", err)
	}
	if _, err := routine.BindClassSupport(view, old); err == nil {
		t.Fatal("detached import source capture rebound in destination")
	}
	for _, columns := range [2][]storage.GinColumn{root.Gin.Columns, root.Gin.Pending} {
		if len(columns) != 1 || columns[0].Binding.Class != c {
			t.Fatal("imported main/pending wrapper retains the wrong captures")
		}
	}
	for slot := 1; slot <= 4; slot++ {
		stamp := c.Support(slot)
		callback, err := catalog.CaptureIndexRoutineCallback(view, stamp, uint16(slot))
		if err != nil || callback.Class != class || callback.Family.Address().ObjectID != ids.OID(c.FamilyOID()) || callback.Validate(view) != nil {
			t.Fatal("imported support stamp does not authenticate destination callback", slot, err)
		}
		if slot >= 3 && (callback.Helper.Origin.Installation != ext.Installation ||
			collision && (stamp.Member == old.Support(slot).Member || stamp.Routine == old.Support(slot).Routine)) {
			t.Fatal("installed support did not follow remapped role", slot)
		}
	}
	query, strategy := ids.OID(c.GinIntarrayQueryType().ID()), c.Search(5)
	member, ok := view.FamilyOperator(ids.OID(c.FamilyOID()), 1007, query, 20, 's')
	if !ok || member.Address().ObjectID != ids.OID(strategy.Member) || member.Operator != ids.OID(strategy.Operator) {
		t.Fatal("strategy 20 lost the destination's asymmetric formal or member")
	}
	op := view.Get(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator}).(*catalog.Operator)
	backer := view.Get(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: op.Function}).(*catalog.Procedure)
	if op.Right != query || op.Origin.Installation != ext.Installation || backer.Origin.Installation != ext.Installation ||
		strategy.Routine != uint32(op.Function) || collision && (query == ids.OID(old.GinIntarrayQueryType().ID()) ||
		c.OID() == old.OID() || c.FamilyOID() == old.FamilyOID() || idx.SQLIndex.Parent == oldIdx.SQLIndex.Parent ||
		idx.Address() == oldIdx.Address() || strategy.Member == old.Search(5).Member || strategy.Operator == old.Search(5).Operator || strategy.Routine == old.Search(5).Routine) {
		t.Fatal("destination identities did not move together")
	}
}

func assertIntarrayOwnerMarkerRejection(t *testing.T, e *core.Engine, dump string, idx *catalog.Relation, root *storage.IndexRoot) {
	t.Helper()
	var line string
	var record extension.OwnerRecord
	for s := range strings.SplitSeq(dump, "\n") {
		r, matched, err := extension.DecodeOwners(strings.TrimPrefix(s, "-- "))
		if err != nil {
			t.Fatal(err)
		}
		if matched && r.Name == "intarray" {
			line, record = s+"\n", r
			break
		}
	}
	before := e.CatalogRead()
	if line == "" || record.Declarations != len(intarrayTransportExtension(before).Installation.Members) {
		t.Fatal("missing exact current owner marker", record.Declarations)
	}
	for _, damage := range []string{"optional_count", "malformed_count", "missing_ordinary", "missing_gin_role", "uncounted_partial"} {
		t.Run(damage, func(t *testing.T) {
			bad := record
			switch damage {
			case "optional_count":
				bad.Declarations--
			case "malformed_count":
				bad.Declarations = -1
			case "missing_ordinary":
				bad.Members = slices.DeleteFunc(slices.Clone(record.Members), func(m extension.MemberOwner) bool { return m.Declaration == nil && m.Name == "gin_owner_extra" })
			case "missing_gin_role", "uncounted_partial":
				bad.Members = slices.DeleteFunc(slices.Clone(record.Members), func(m extension.MemberOwner) bool {
					return m.Declaration != nil && *m.Declaration == extension.IntarrayGINConsistentSlot
				})
				if damage == "uncounted_partial" {
					bad.Declarations = 0
				}
			}
			altered, err := marker.Line(extension.OwnersMarker, bad)
			if err != nil {
				t.Fatal(err)
			}
			if altered == line {
				t.Fatal("test did not alter actual dump marker")
			}
			err = engine.Restore(t.Context(), e, strings.NewReader(strings.Replace(dump, line, altered, 1)))
			if err == nil || !strings.Contains(err.Error(), "invalid extension owner metadata") || e.CatalogRead().State() != before.State() || e.Storage.IndexRoots[idx.Address()] != root {
				t.Fatal("altered marker laundered owner authority or changed the database", err)
			}
		})
	}
}

func testIntarrayGINReusedFamilyReplay(t *testing.T) {
	ctx := t.Context()
	source := engine.New()
	for _, q := range []string{
		"CREATE SCHEMA gin_transport_reuse",
		"CREATE SCHEMA gin_transport_reuse_final",
		"CREATE ROLE gin_transport_family_owner",
		"GRANT USAGE,CREATE ON SCHEMA gin_transport_reuse,gin_transport_reuse_final TO gin_transport_family_owner",
		"CREATE OPERATOR FAMILY gin_transport_reuse.gin__int_ops USING gin",
		"ALTER OPERATOR FAMILY gin_transport_reuse.gin__int_ops USING gin ADD OPERATOR 21 pg_catalog.=(integer,integer), FUNCTION 1 (integer,integer) pg_catalog.btint4cmp(integer,integer)",
		"ALTER OPERATOR FAMILY gin_transport_reuse.gin__int_ops USING gin OWNER TO gin_transport_family_owner",
		"CREATE EXTENSION intarray SCHEMA gin_transport_reuse",
		"CREATE TABLE gin_transport_rows(id integer,a integer[])",
		"INSERT INTO gin_transport_rows VALUES(1,'{2}'),(2,'{}')",
		"CREATE INDEX gin_transport_i ON gin_transport_rows USING gin(a gin_transport_reuse.gin__int_ops)",
		"ALTER OPERATOR FAMILY gin_transport_reuse.gin__int_ops USING gin SET SCHEMA gin_transport_reuse_final",
		"ALTER OPERATOR FAMILY gin_transport_reuse_final.gin__int_ops USING gin RENAME TO gin_transport_reused_family",
		"INSERT INTO gin_transport_rows VALUES(3,'{1}')",
	} {
		enginetest.Run(t, source, q)
	}
	var dump bytes.Buffer
	if err := engine.Dump(ctx, source, &dump); err != nil {
		t.Fatal(err)
	}
	target := engine.New()
	enginetest.Run(t, target, "CREATE ROLE gin_transport_family_owner")
	if err := engine.Restore(ctx, target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	ext := intarrayTransportExtension(view)
	if len(ext.Installation.Members) != extension.IntarrayFixedMemberCount {
		t.Fatal("Restore synthesized an owned family for a reused class")
	}
	var marked bool
	for line := range strings.SplitSeq(dump.String(), "\n") {
		record, matched, err := extension.DecodeOwners(strings.TrimPrefix(line, "-- "))
		if err != nil {
			t.Fatal(err)
		}
		if matched && record.Name == "intarray" {
			marked = record.Declarations == len(ext.Installation.Members)
			break
		}
	}
	if !marked {
		t.Fatal("reused family did not use the exact optional declaration count")
	}
	idx, root := ginInstalledRoot(t, target, "gin_transport_i")
	assertIntarrayTransportProbe(t, target, view, idx, root, ginInput(t, idx.SQLIndex.Keys[0].Class.GinIntarrayQueryType(), "!2"), 2, 3)

	// A replacement can keep every OID and still mint a fresh query_int codec.
	// The exact formerly live class remains valid only in its predecessor view.
	priorView, priorRoot := view, root
	priorClass := idx.SQLIndex.Keys[0].Class
	if _, err := target.ReplaceCatalog(ctx, target, priorView); err != nil {
		t.Fatal(err)
	}
	view = target.CatalogRead()
	idx, root = ginInstalledRoot(t, target, "gin_transport_i")
	class := idx.SQLIndex.Keys[0].Class
	priorQuery, query := priorClass.GinIntarrayQueryType(), class.GinIntarrayQueryType()
	if !class.SameIdentity(priorClass) || query == priorQuery || query.ID() != priorQuery.ID() ||
		root == priorRoot || root.Gin == priorRoot.Gin || !index.ConstructionMatches(root, idx) {
		t.Fatal("same-OID replacement did not capture its reminted codec and root")
	}
	if _, err := routine.BindClassSupport(priorView, priorClass); err != nil {
		t.Fatal("replacement invalidated the captured predecessor", err)
	}
	if _, err := routine.BindClassSupport(view, priorClass); err == nil {
		t.Fatal("same-OID replacement admitted the old class capture")
	}
	assertIntarrayForeignProbe(t, root, view, ginInput(t, priorQuery, "!2"))
	assertIntarrayTransportProbe(t, target, view, idx, root, ginInput(t, query, "!2"), 2, 3)

	family, loose := intarrayTransportLooseFamily(t, target, view)
	if ids.OID(idx.SQLIndex.Keys[0].Class.FamilyOID()) != family.Address().ObjectID {
		t.Fatal("index class did not adopt the relocated ordinary family")
	}
	enginetest.Run(t, target, "DROP EXTENSION intarray CASCADE")
	retired := target.CatalogRead()
	for _, d := range loose {
		if retired.Get(d.Address()) != d {
			t.Fatal("extension retirement lost a real loose survivor", d.Address())
		}
	}
	if retired.Get(family.Address()) != family || retired.Get(idx.Address()) != nil {
		t.Fatal("extension retirement changed the ordinary family or left the dependent index")
	}
	dump.Reset()
	if err := engine.Dump(ctx, target, &dump); err != nil {
		t.Fatal(err)
	}
	restored := engine.New()
	enginetest.Run(t, restored, "CREATE ROLE gin_transport_family_owner")
	if err := engine.Restore(ctx, restored, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	family, loose = intarrayTransportLooseFamily(t, restored, restored.CatalogRead())
	for _, d := range restored.CatalogRead().Descriptors() {
		switch row := d.(type) {
		case *catalog.OperatorFamilyOperator:
			if row.Family == family.Address().ObjectID && !slices.Contains(loose, d) {
				t.Fatal("retired family restore gained a phantom operator", row)
			}
		case *catalog.OperatorFamilySupport:
			if row.Family == family.Address().ObjectID && !slices.Contains(loose, d) {
				t.Fatal("retired family restore gained a phantom procedure", row)
			}
		}
	}
	enginetest.Run(t, restored, "ALTER OPERATOR FAMILY gin_transport_reuse_final.gin_transport_reused_family USING gin RENAME TO gin__int_ops")
	beforeReinstall := restored.CatalogRead()
	_, err := enginetest.Execute(restored, ctx, enginetest.Statement(t, "CREATE EXTENSION intarray SCHEMA gin_transport_reuse_final"), nil)
	var diag *sqlstate.Error
	if !errors.As(err, &diag) || diag.Code != "23505" || diag.Constraint != "pg_amop_fam_strat_index" ||
		diag.Detail != fmt.Sprintf("Key (amopfamily, amoplefttype, amoprighttype, amopstrategy)=(%d, 2277, 2277, 6) already exists.", family.Address().ObjectID) ||
		restored.CatalogRead().State() != beforeReinstall.State() {
		t.Fatalf("post-retirement restored reinstall did not fail atomically with 23505: %#v (%v)", diag, err)
	}
	enginetest.Run(t, restored, "DROP OPERATOR FAMILY gin_transport_reuse_final.gin__int_ops USING gin")
	for _, d := range loose {
		if restored.CatalogRead().Get(d.Address()) != nil {
			t.Fatal("restored loose member lost its real AUTO edge to the family", d.Address())
		}
	}
}

func testIntarrayGINLegacyOwnerReplay(t *testing.T) {
	ctx := t.Context()
	source := engine.New()
	for _, q := range []string{
		"CREATE EXTENSION intarray",
		"CREATE TABLE gin_owner_extra (id integer)",
		"ALTER EXTENSION intarray ADD TABLE gin_owner_extra",
		"CREATE TABLE gin_legacy_rows (id integer, a integer[])",
		"INSERT INTO gin_legacy_rows VALUES (1,'{2,2}'),(2,'{}'),(3,NULL),(4,'{3}')",
	} {
		enginetest.Run(t, source, q)
	}
	var dump bytes.Buffer
	if err := engine.Dump(ctx, source, &dump); err != nil {
		t.Fatal(err)
	}
	// Construct a genuine pre-GIN dump: omit both the GIN marker entries and
	// the per-object replay statements a pre-GIN dumper could never have emitted,
	// leaving the installer's newly created GIN suffix attached to intarray.
	var line string
	var record extension.OwnerRecord
	var filtered strings.Builder
	for s := range strings.SplitSeq(dump.String(), "\n") {
		if r, matched, err := extension.DecodeOwners(strings.TrimPrefix(s, "-- ")); err != nil {
			t.Fatal(err)
		} else if matched && r.Name == "intarray" {
			line, record = s+"\n", r
			filtered.WriteString(line)
			continue
		}
		if strings.Contains(s, "ginint4_queryextract") || strings.Contains(s, "ginint4_consistent") || strings.Contains(s, "gin__int_ops") ||
			strings.Contains(s, "g_int_") || strings.Contains(s, "g_intbig_") || strings.Contains(s, "gist__int_ops") || strings.Contains(s, "gist__intbig_ops") {
			continue
		}
		if s != "" {
			filtered.WriteString(s)
			filtered.WriteByte('\n')
		}
	}
	if line == "" {
		t.Fatal("missing intarray owner marker")
	}
	legacy := record
	legacy.Declarations = 0
	const firstIndexSlot = extension.IntarrayQueryOperatorStart + 2
	legacy.Members = slices.DeleteFunc(slices.Clone(record.Members), func(m extension.MemberOwner) bool {
		return m.Declaration != nil && *m.Declaration >= firstIndexSlot
	})
	if wantStripped := extension.IntarrayMemberCount - firstIndexSlot; len(legacy.Members) != len(record.Members)-wantStripped {
		t.Fatalf("expected %d stripped index roles, got %d -> %d", wantStripped, len(record.Members), len(legacy.Members))
	}
	legacyLine, err := marker.Line(extension.OwnersMarker, legacy)
	if err != nil {
		t.Fatal(err)
	}
	baseDump := filtered.String()
	legacyDump := strings.Replace(baseDump, line, legacyLine, 1)
	target := engine.New()
	if err := engine.Restore(ctx, target, strings.NewReader(legacyDump)); err != nil {
		t.Fatalf("genuine legacy owner replay rejected: %v", err)
	}
	enginetest.Run(t, target, "CREATE INDEX gin_legacy_i ON gin_legacy_rows USING gin (a public.gin__int_ops)")
	view := target.CatalogRead()
	idx, root := ginInstalledRoot(t, target, "gin_legacy_i")
	if bound, err := routine.BindClassSupport(view, idx.SQLIndex.Keys[0].Class); err != nil || bound != idx.SQLIndex.Keys[0].Class {
		t.Fatalf("legacy replay did not leave a bindable gin__int_ops index: %v", err)
	}
	assertIntarrayTransportProbe(t, target, view, idx, root, ginInput(t, idx.SQLIndex.Keys[0].Class.GinIntarrayQueryType(), "!2"), 2, 4)
	ext := intarrayTransportExtension(view)
	extraAddr := view.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Name: "gin_owner_extra"})
	if extraAddr == (ids.ObjectAddress{}) || !slices.Contains(ext.Members, extraAddr) {
		t.Fatal("legacy replay lost ordinary extension member gin_owner_extra")
	}

	t.Run("missing_ordinary", func(t *testing.T) {
		bad := legacy
		bad.Members = slices.DeleteFunc(slices.Clone(legacy.Members), func(m extension.MemberOwner) bool {
			return m.Declaration == nil && m.Name == "gin_owner_extra"
		})
		badLine, err := marker.Line(extension.OwnersMarker, bad)
		if err != nil {
			t.Fatal(err)
		}
		err = engine.Restore(ctx, target, strings.NewReader(strings.Replace(baseDump, line, badLine, 1)))
		if err == nil || !strings.Contains(err.Error(), "invalid extension owner metadata") ||
			target.CatalogRead().State() != view.State() || target.Storage.IndexRoots[idx.Address()] != root {
			t.Fatalf("legacy marker with omitted ordinary survivor was not rejected atomically: %v", err)
		}
	})

	t.Run("mutated_suffix", func(t *testing.T) {
		mutatedDump := strings.Replace(legacyDump, legacyLine, "ALTER OPERATOR CLASS public.gin__int_ops USING gin RENAME TO gin_legacy_renamed;\n"+legacyLine, 1)
		err = engine.Restore(ctx, target, strings.NewReader(mutatedDump))
		if err == nil || !strings.Contains(err.Error(), "invalid extension owner metadata") ||
			target.CatalogRead().State() != view.State() || target.Storage.IndexRoots[idx.Address()] != root {
			t.Fatalf("legacy marker with mutated GIN suffix was not rejected atomically: %v", err)
		}
	})
}

func testIntarrayGINRetiredCallbackAndDetachedMove(t *testing.T) {
	ctx := t.Context()
	t.Run("retired_callback_dump_restore", func(t *testing.T) {
		source := engine.New()
		for _, q := range []string{
			"CREATE EXTENSION intarray",
			"ALTER EXTENSION intarray DROP FUNCTION ginint4_consistent(internal,smallint,integer[],integer,internal,internal,internal,internal)",
			"DROP FUNCTION ginint4_consistent(internal,smallint,integer[],integer,internal,internal,internal,internal)",
		} {
			enginetest.Run(t, source, q)
		}
		var dump bytes.Buffer
		if err := engine.Dump(ctx, source, &dump); err != nil {
			t.Fatalf("Dump failed after legal retirement of loose ginint4_consistent: %v", err)
		}
		restored := engine.New()
		if err := engine.Restore(ctx, restored, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatalf("Restore failed after legal retirement of loose ginint4_consistent: %v", err)
		}
		view := restored.CatalogRead()
		ext := intarrayTransportExtension(view)
		if err := extension.StockIntarray.ValidateExtension(view, ext); err != nil {
			t.Fatalf("restored intarray extension invalid after loose callback retirement: %v", err)
		}
		class, ok := view.OperatorClass(ext.Installation.Members[extension.IntarrayGINClassSlot].ObjectID)
		if !ok {
			t.Fatal("missing surviving gin__int_ops class after restore")
		}
		if _, ok := view.FamilySupport(class.Family, 1007, 1007, 4); ok {
			t.Fatal("retired slot-4 support row reappeared after restore")
		}
		if _, err := extension.IntarrayGINClassBindings(view, class); err == nil {
			t.Fatal("unbindable class with retired callback acquired binding authority after restore")
		}
	})

	t.Run("detached_member_schema_move", func(t *testing.T) {
		e := engine.New()
		for _, q := range []string{
			"CREATE EXTENSION intarray",
			"CREATE SCHEMA gin_detached_dest",
			"CREATE TABLE gin_detached_rows (id integer, a integer[])",
			"INSERT INTO gin_detached_rows VALUES (1,'{2,2}'),(2,'{}'),(3,'{1}')",
			"CREATE INDEX gin_detached_i ON gin_detached_rows USING gin (a public.gin__int_ops)",
			"ALTER EXTENSION intarray DROP OPERATOR CLASS public.gin__int_ops USING gin",
		} {
			enginetest.Run(t, e, q)
		}
		_, beforeRoot := ginInstalledRoot(t, e, "gin_detached_i")
		enginetest.Run(t, e, "ALTER EXTENSION intarray SET SCHEMA gin_detached_dest")
		view := e.CatalogRead()
		idx, root := ginInstalledRoot(t, e, "gin_detached_i")
		compoundSharedPresentation(t, beforeRoot, root)
		class, ok := view.OperatorClass(ids.OID(idx.SQLIndex.Keys[0].Class.OID()))
		if !ok || class.Namespace().ObjectID != ids.PublicNamespaceOID {
			t.Fatalf("detached gin__int_ops did not remain in public: %#v", class)
		}
		assertIntarrayTransportProbe(t, e, view, idx, root, ginInput(t, idx.SQLIndex.Keys[0].Class.GinIntarrayQueryType(), "!2"), 2, 3)
	})
}

func intarrayTransportLooseFamily(t *testing.T, e *core.Engine, view catalog.Read) (*catalog.OperatorFamily, []catalog.Descriptor) {
	t.Helper()
	ns := view.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "gin_transport_reuse_final"})
	family, ok := view.OperatorFamily(view.NameAddress(catalog.FamilyNameKey(ns, 2742, "gin_transport_reused_family")))
	if !ok || family.Origin != nil || catalog.ExtensionMembership(family) != (ids.ObjectAddress{}) {
		t.Fatal("ordinary family lost its live identity or became an installed declaration")
	}
	owner, ok := e.RoleStore.Published.Root.Read(family.Owner).Lookup("gin_transport_family_owner")
	if !ok || owner.Ref != family.Owner {
		t.Fatal("ordinary family did not retain its live owner")
	}
	id := family.Address().ObjectID
	equal, hasEqual := view.FamilyOperator(id, 2277, 2277, 6, 's')
	custom, hasCustom := view.FamilyOperator(id, 23, 23, 21, 's')
	cmpArray, hasCmpArray := view.FamilySupport(id, 1007, 1007, 1)
	cmpInt, hasCmpInt := view.FamilySupport(id, 23, 23, 1)
	if !hasEqual || equal.Operator != 1070 || !hasCustom || custom.Operator != 96 || !hasCmpArray || cmpArray.Function != 351 ||
		!hasCmpInt || cmpInt.Function != 351 || !cmpArray.CatalogVisible || !cmpInt.CatalogVisible {
		t.Fatal("loose strategy/association dependencies did not survive replay")
	}
	loose := []catalog.Descriptor{equal, custom, cmpArray, cmpInt}
	for _, d := range loose {
		if catalog.OperatorFamilyMemberOwner(d) != (ids.ObjectAddress{}) ||
			!slices.Contains(catalog.OperatorFamilyDependencies(view, d), catalog.FamilyDependency{Address: family.Address(), Kind: 'a'}) {
			t.Fatal("loose member acquired a class owner or lost its AUTO edge", d.Address())
		}
	}
	return family, loose
}
