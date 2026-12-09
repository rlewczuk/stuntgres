package catalogindexes_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func sortedBags(t testing.TB, e *core.Engine) map[string][][]string {
	t.Helper()
	ctx := context.Background()
	queries := map[string]string{
		"pg_class":      "SELECT oid, relname, relnamespace, relowner, relacl::text FROM pg_class ORDER BY oid",
		"pg_constraint": "SELECT oid, conname, conrelid, contypid FROM pg_constraint ORDER BY oid",
		"pg_depend":     "SELECT classid, objid, objsubid, refclassid, refobjid, refobjsubid, deptype FROM pg_depend ORDER BY classid, objid, objsubid, refclassid, refobjid, refobjsubid, deptype",
		"pg_shdepend":   "SELECT dbid, classid, objid, objsubid, refclassid, refobjid, deptype FROM pg_shdepend ORDER BY dbid, classid, objid, objsubid, refclassid, refobjid, deptype",
	}
	bags := make(map[string][][]string, len(queries))
	for name, q := range queries {
		raw := querySQLValues(t, e, q)
		rows := make([][]string, len(raw))
		for i, r := range raw {
			cells := make([]string, len(r))
			for j, v := range r {
				if v.IsNull() {
					cells[j] = "<NULL>"
					continue
				}
				text, err := v.Type().Output(ctx, v)
				if err != nil {
					t.Fatal(name, err)
				}
				cells[j] = text
			}
			rows[i] = cells
		}
		bags[name] = rows
	}
	return bags
}

func TestCatalogIndexRebuildFromAuthority(t *testing.T) {
	e := engine.New()
	ctx := context.Background()

	// Populate local relations, roles, and membership edges from two distinct grantors.
	s := enginetest.StartSession(t, e, nil)
	for _, stmt := range []string{
		"CREATE TABLE sir_rb_t(id int PRIMARY KEY, v text)",
		"INSERT INTO sir_rb_t VALUES (1, 'a'), (2, 'b')",
		"CREATE INDEX sir_rb_t_v ON sir_rb_t(v)",
		"CREATE VIEW sir_rb_v AS SELECT id, v FROM sir_rb_t",
		"CREATE ROLE sir_rb_role",
		"CREATE ROLE sir_rb_grantor",
		"CREATE ROLE sir_rb_member",
		"GRANT sir_rb_role TO sir_rb_grantor WITH ADMIN OPTION",
		"GRANT sir_rb_role TO sir_rb_member",
		"SET ROLE sir_rb_grantor",
		"GRANT sir_rb_role TO sir_rb_member",
		"RESET ROLE",
	} {
		enginetest.SessionSQL(t, s, stmt)
	}

	// Verify two distinct grantors exist in pg_auth_members for sir_rb_role/sir_rb_member.
	memberEdges := enginetest.Tuples(enginetest.Run(t, e,
		"SELECT count(DISTINCT grantor) FROM pg_auth_members m JOIN pg_authid r ON r.oid=m.roleid JOIN pg_authid u ON u.oid=m.member WHERE r.rolname='sir_rb_role' AND u.rolname='sir_rb_member'"))
	if len(memberEdges) != 1 || memberEdges[0][0] != int64(2) {
		t.Fatalf("expected 2 distinct grantors in pg_auth_members, got %v", memberEdges)
	}

	bagsBefore := sortedBags(t, e)
	nsBefore, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace")
	heapBefore := enginetest.Tuples(enginetest.Run(t, e, "SELECT id, v FROM sir_rb_t ORDER BY id"))
	userIdxRef := enginetest.RoleTableRef(t, e, "sir_rb_t_v")
	e.Mu.Lock()
	userIdxBefore := e.Storage.IndexRoots[userIdxRef.Address]
	e.Mu.Unlock()
	if userIdxBefore == nil || nsBefore == nil {
		t.Fatalf("missing baseline state: userIdx=%p ns=%p", userIdxBefore, nsBefore)
	}

	// Rebuild populated local (pg_class), populated shared (pg_authid, pg_auth_members),
	// and genuinely empty local/shared (pg_seclabel, pg_shseclabel) catalogs twice.
	targets := []ids.OID{pgcatalog.ClassOID, ids.RoleClassID, pgcatalog.AuthMembersOID, 3596, pgcatalog.ShseclabelOID}
	var lastClassCell *index.CatalogCell
	var lastClassRoots []*index.CatalogRoot
	for _, oid := range targets {
		rb1, err := e.PrepareCatalogIndexRebuild(ctx, oid)
		if err != nil {
			t.Fatalf("prepare 1 (%d): %v", oid, err)
		}
		if err := rb1.Validate(ctx); err != nil {
			t.Fatalf("validate 1 (%d): %v", oid, err)
		}
		if err := rb1.Install(); err != nil {
			t.Fatalf("install 1 (%d): %v", oid, err)
		}
		cell1 := rb1.Cell()

		rb2, err := e.PrepareCatalogIndexRebuild(ctx, oid)
		if err != nil {
			t.Fatalf("prepare 2 (%d): %v", oid, err)
		}
		if err := rb2.Validate(ctx); err != nil {
			t.Fatalf("validate 2 (%d): %v", oid, err)
		}
		if err := rb2.Install(); err != nil {
			t.Fatalf("install 2 (%d): %v", oid, err)
		}
		cell2 := rb2.Cell()

		if cell2 == cell1 || cell2.Generation == cell1.Generation {
			t.Fatalf("rebuild(%d) did not allocate a fresh cell: %p/%d vs %p/%d", oid, cell2, cell2.Generation, cell1, cell1.Generation)
		}
		if len(cell2.Rows) > 0 && &cell2.Rows[0] == &cell1.Rows[0] {
			t.Fatalf("rebuild(%d) reused Rows backing", oid)
		}
		var roots2 []*index.CatalogRoot
		for _, def := range pgcatalog.CatalogIndexesOf(oid) {
			r1, err := cell1.Root(ctx, def.IndexOID)
			if err != nil {
				t.Fatal(err)
			}
			r2, err := cell2.Root(ctx, def.IndexOID)
			if err != nil {
				t.Fatal(err)
			}
			if r2 == r1 || r2.Serial == r1.Serial {
				t.Fatalf("rebuild(%s) did not produce a new root/serial", def.Name)
			}
			if len(r2.Entries) > 0 && &r2.Entries[0] == &r1.Entries[0] {
				t.Fatalf("rebuild(%s) reused Entries backing", def.Name)
			}
			assertRootMatchesAuthority(t, e, cell2, def, r2)
			roots2 = append(roots2, r2)
		}
		if oid == 3596 || oid == pgcatalog.ShseclabelOID {
			if len(cell2.Rows) != 0 {
				t.Fatalf("empty catalog %d had %d rows", oid, len(cell2.Rows))
			}
		}
		if oid == 3596 {
			// pg_seclabel is served: query capture must observe the installed cell.
			if got, _ := captureImplicitCatalogCell(t, e, "SELECT * FROM pg_seclabel"); got != cell2 {
				t.Fatalf("served pg_seclabel cell not selected after Install: %p vs %p", got, cell2)
			}
		}
		if oid == pgcatalog.ClassOID {
			lastClassCell, lastClassRoots = cell2, roots2
		}
	}

	// Unselected catalog, SQL bags, ACLs, owners, user heap and user index root unchanged.
	bagsAfter := sortedBags(t, e)
	if !reflect.DeepEqual(bagsAfter, bagsBefore) {
		t.Fatal("catalog SQL bags/ACLs/owners changed after rebuild")
	}
	if nsAfter, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace"); nsAfter != nsBefore {
		t.Fatalf("unselected served catalog pg_namespace changed: %p vs %p", nsAfter, nsBefore)
	}
	heapAfter := enginetest.Tuples(enginetest.Run(t, e, "SELECT id, v FROM sir_rb_t ORDER BY id"))
	if !reflect.DeepEqual(heapAfter, heapBefore) {
		t.Fatalf("user heap changed: %v vs %v", heapAfter, heapBefore)
	}
	e.Mu.Lock()
	userIdxAfter := e.Storage.IndexRoots[userIdxRef.Address]
	e.Mu.Unlock()
	if userIdxAfter != userIdxBefore {
		t.Fatalf("user index root changed: %p vs %p", userIdxAfter, userIdxBefore)
	}

	// Wrong-old-root non-copying proof: a deliberately corrupted pg_class cell
	// with a duplicated (relname, relnamespace) key is never read by rebuild.
	view := e.CatalogRead()
	classSource, _ := view.Relation(relationAddress(pgcatalog.ClassOID))
	classDefs := pgcatalog.CatalogIndexesOf(pgcatalog.ClassOID)
	classIndexes := make([]*catalog.Relation, len(classDefs))
	for i, d := range classDefs {
		classIndexes[i], _ = view.Relation(relationAddress(d.IndexOID))
	}
	corruptRows := slices.Clone(lastClassCell.Rows)
	dupRow := slices.Clone(corruptRows[0])
	fakeOID, err := sqltype.OIDValue(classSource.Columns[0].Usage.Type, 99997)
	if err != nil {
		t.Fatal(err)
	}
	dupRow[0] = fakeOID
	corruptRows = append(corruptRows, dupRow)
	corruptCell := index.NewCatalogCell(view, classSource, classIndexes, corruptRows, false)
	if _, err := corruptCell.Root(ctx, 2663); err == nil {
		t.Fatal("corrupted cell must reject duplicate pg_class_relname_nsp_index key")
	}

	rb3, err := e.PrepareCatalogIndexRebuild(ctx, pgcatalog.ClassOID)
	if err != nil {
		t.Fatalf("rebuild after corrupted cell: %v", err)
	}
	if err := rb3.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := rb3.Install(); err != nil {
		t.Fatal(err)
	}
	cell3 := rb3.Cell()
	if &cell3.Rows[0] == &lastClassCell.Rows[0] || &cell3.Rows[0] == &corruptCell.Rows[0] {
		t.Fatal("rebuilt pg_class cell aliased prior or corrupted rows")
	}
	for i, def := range classDefs {
		r3, err := cell3.Root(ctx, def.IndexOID)
		if err != nil {
			t.Fatal(err)
		}
		if &r3.Entries[0] == &lastClassRoots[i].Entries[0] {
			t.Fatalf("rebuilt %s aliased prior entries", def.Name)
		}
		assertRootMatchesAuthority(t, e, cell3, def, r3)
	}
}

func TestCatalogIndexRebuildLifecycle(t *testing.T) {
	e := engine.New()
	ctx := context.Background()

	// Unknown / undeclared catalog rejected before capture.
	if _, err := e.PrepareCatalogIndexRebuild(ctx, 999999); err == nil {
		t.Fatal("unknown OID must fail")
	}
	if _, err := e.PrepareCatalogIndexRebuild(ctx, pgcatalog.IndexesOID); err == nil {
		t.Fatal("virtual view pg_indexes must fail")
	}

	// Single-use lifecycle: Install before Validate, twice, after Discard, Validate after Discard.
	r1, err := e.PrepareCatalogIndexRebuild(ctx, 2615)
	if err != nil {
		t.Fatal(err)
	}
	if err := r1.Install(); err == nil {
		t.Fatal("Install before Validate must fail")
	}
	if err := r1.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r1.Install(); err != nil {
		t.Fatal(err)
	}
	if err := r1.Install(); err == nil {
		t.Fatal("second Install must fail")
	}
	if err := r1.Validate(ctx); err == nil {
		t.Fatal("Validate after Install must fail")
	}
	r2, err := e.PrepareCatalogIndexRebuild(ctx, 2615)
	if err != nil {
		t.Fatal(err)
	}
	if err := r2.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	r2.Discard()
	if err := r2.Install(); err == nil {
		t.Fatal("Install after Discard must fail")
	}
	r3, err := e.PrepareCatalogIndexRebuild(ctx, 2615)
	if err != nil {
		t.Fatal(err)
	}
	r3.Discard()
	if err := r3.Validate(ctx); err == nil {
		t.Fatal("Validate after Discard must fail")
	}

	// Second database on the same cluster for shared/peer fence checks.
	enginetest.Run(t, e, "CREATE DATABASE sir_lc_peer")
	e.Mu.Lock()
	peer := e.Cluster.Targets["sir_lc_peer"]
	e.Mu.Unlock()
	if peer == nil {
		t.Fatal("missing peer database engine")
	}

	// Fence helper: prepare on target, run mutator, assert Install -> ErrCatalogReplaced
	// and served pg_namespace cell after mutation is unchanged.
	checkFence := func(name string, oid ids.OID, mutate func()) {
		t.Helper()
		rb, err := e.PrepareCatalogIndexRebuild(ctx, oid)
		if err != nil {
			t.Fatalf("%s: prepare: %v", name, err)
		}
		if err := rb.Validate(ctx); err != nil {
			t.Fatalf("%s: validate: %v", name, err)
		}
		mutate()
		beforeReject, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace")
		if err := rb.Install(); !errors.Is(err, ids.ErrCatalogReplaced) {
			t.Fatalf("%s: Install err = %v, want ErrCatalogReplaced", name, err)
		}
		if afterReject, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace"); afterReject != beforeReject {
			t.Fatalf("%s: failed Install mutated frontier cell", name)
		}
	}

	checkFence("local-DDL", 2615, func() {
		enginetest.Run(t, e, "CREATE TABLE sir_lc_a(id int)")
	})
	checkFence("peer-role", ids.RoleClassID, func() {
		enginetest.Run(t, peer, "CREATE ROLE sir_lc_peer_role")
	})
	checkFence("drop-recreate-same-name", pgcatalog.ClassOID, func() {
		enginetest.Run(t, e, "DROP TABLE sir_lc_a")
		enginetest.Run(t, e, "CREATE TABLE sir_lc_a(id int)")
	})
	checkFence("peer-shdepend", pgcatalog.ShdependOID, func() {
		enginetest.Run(t, peer, "CREATE TABLE sir_lc_peer_t(id int)")
	})
	checkFence("reset", 2615, func() {
		if err := engine.Reset(ctx, e); err != nil {
			t.Fatal(err)
		}
	})
	var dump bytes.Buffer
	if err := engine.Dump(ctx, e, &dump); err != nil {
		t.Fatal(err)
	}
	checkFence("restore", 2615, func() {
		if err := engine.Restore(ctx, e, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
	})

	// Disjoint second database's frontier is unaffected by an Install on e.
	peerBefore, _ := captureImplicitCatalogCell(t, peer, "SELECT oid FROM pg_namespace")
	rLocal, err := e.PrepareCatalogIndexRebuild(ctx, 2615)
	if err != nil {
		t.Fatal(err)
	}
	if err := rLocal.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := rLocal.Install(); err != nil {
		t.Fatal(err)
	}
	if peerAfter, _ := captureImplicitCatalogCell(t, peer, "SELECT oid FROM pg_namespace"); peerAfter != peerBefore {
		t.Fatalf("peer database frontier affected by local Install: %p vs %p", peerAfter, peerBefore)
	}

	// Cancellation during capture (pre-canceled), during sort (counting ctx), during Validate.
	preCanceled, cancelPre := context.WithCancel(ctx)
	cancelPre()
	if _, err := e.PrepareCatalogIndexRebuild(preCanceled, 2615); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled Prepare err = %v", err)
	}

	// Measure total Err() calls for pg_class Prepare, then cancel deterministically inside sort.
	dryCtx := newCountingCancelContext(ctx, 0)
	dryRB, err := e.PrepareCatalogIndexRebuild(dryCtx, pgcatalog.ClassOID)
	dryCtx.cancel()
	if err != nil {
		t.Fatal(err)
	}
	dryRB.Discard()
	totalCalls := dryCtx.calls.Load()
	sortCancelCtx := newCountingCancelContext(ctx, max(2, totalCalls-50))
	defer sortCancelCtx.cancel()
	if _, err := e.PrepareCatalogIndexRebuild(sortCancelCtx, pgcatalog.ClassOID); !errors.Is(err, context.Canceled) {
		t.Fatalf("sort-phase canceled Prepare err = %v (total=%d)", err, totalCalls)
	}

	// Also verify direct BuildCatalogRoot cancellation inside sort comparator.
	classRB, err := e.PrepareCatalogIndexRebuild(ctx, pgcatalog.ClassOID)
	if err != nil {
		t.Fatal(err)
	}
	classCell := classRB.Cell()
	classRB.Discard()
	directSortLimit := int64(1 + (len(classCell.Rows)+255)/256 + 3)
	directSortCtx := newCountingCancelContext(ctx, directSortLimit)
	defer directSortCtx.cancel()
	classOIDIdx, _ := e.CatalogRead().Relation(relationAddress(2662))
	if _, err := index.BuildCatalogRoot(directSortCtx, e.CatalogRead(), classCell.Source, classOIDIdx, classCell.Rows, classCell.Generation); !errors.Is(err, context.Canceled) {
		t.Fatalf("BuildCatalogRoot sort cancel err = %v", err)
	}

	// Cancellation during Validate leaves candidate uninstalled and non-installable.
	valRB, err := e.PrepareCatalogIndexRebuild(ctx, 2615)
	if err != nil {
		t.Fatal(err)
	}
	valCanceled := newCountingCancelContext(ctx, 2)
	defer valCanceled.cancel()
	if err := valRB.Validate(valCanceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("Validate cancel err = %v", err)
	}
	if err := valRB.Install(); err == nil {
		t.Fatal("Install must fail after canceled Validate")
	}

	// Cancel AFTER Install: root stays selected (late cancellation cannot retract).
	lateCtx, lateCancel := context.WithCancel(ctx)
	lateRB, err := e.PrepareCatalogIndexRebuild(lateCtx, 2615)
	if err != nil {
		t.Fatal(err)
	}
	if err := lateRB.Validate(lateCtx); err != nil {
		t.Fatal(err)
	}
	if err := lateRB.Install(); err != nil {
		t.Fatal(err)
	}
	lateCancel()
	if got, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace"); got != lateRB.Cell() {
		t.Fatalf("late cancel retracted installed cell: %p vs %p", got, lateRB.Cell())
	}

	// Concurrent rebuild + DDL + role mutations (RACE=1, barrier-synchronized, no sleeps).
	tableCreates := make([]parser.Statement, 10)
	tableDrops := make([]parser.Statement, 10)
	roleCreates := make([]parser.Statement, 10)
	roleDrops := make([]parser.Statement, 10)
	for i := range 10 {
		tableCreates[i] = enginetest.Statement(t, fmt.Sprintf("CREATE TABLE sir_race_t_%d(a int)", i))
		tableDrops[i] = enginetest.Statement(t, fmt.Sprintf("DROP TABLE sir_race_t_%d", i))
		roleCreates[i] = enginetest.Statement(t, fmt.Sprintf("CREATE ROLE sir_race_r_%d", i))
		roleDrops[i] = enginetest.Statement(t, fmt.Sprintf("DROP ROLE sir_race_r_%d", i))
	}
	start := make(chan struct{})
	errCh := make(chan error, 3)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		<-start
		for i := range 20 {
			oid := []ids.OID{2615, pgcatalog.ClassOID, ids.RoleClassID}[i%3]
			rb, err := e.PrepareCatalogIndexRebuild(ctx, oid)
			if err != nil {
				errCh <- fmt.Errorf("concurrent prepare %d: %w", oid, err)
				return
			}
			if err := rb.Validate(ctx); err != nil {
				errCh <- fmt.Errorf("concurrent validate %d: %w", oid, err)
				return
			}
			if err := rb.Install(); err != nil && !errors.Is(err, ids.ErrCatalogReplaced) {
				errCh <- fmt.Errorf("concurrent install %d: %w", oid, err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := range 10 {
			created := false
			for range 10 {
				_, err := enginetest.Execute(e, ctx, tableCreates[i], nil)
				if err == nil {
					created = true
					break
				}
				if err.Error() != "stuntgres: authorization changed before publication" {
					errCh <- err
					return
				}
			}
			if !created {
				continue
			}
			for range 10 {
				_, err := enginetest.Execute(e, ctx, tableDrops[i], nil)
				if err == nil {
					break
				}
				if err.Error() != "stuntgres: authorization changed before publication" {
					errCh <- err
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := range 10 {
			created := false
			for range 10 {
				_, err := enginetest.Execute(peer, ctx, roleCreates[i], nil)
				if err == nil {
					created = true
					break
				}
				if err.Error() != "stuntgres: authorization changed before publication" {
					errCh <- err
					return
				}
			}
			if !created {
				continue
			}
			for range 10 {
				_, err := enginetest.Execute(peer, ctx, roleDrops[i], nil)
				if err == nil {
					break
				}
				if err.Error() != "stuntgres: authorization changed before publication" {
					errCh <- err
					return
				}
			}
		}
	}()
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	// Engine and frontier remain healthy and rebuildable after concurrent stress.
	finalRB, err := e.PrepareCatalogIndexRebuild(ctx, pgcatalog.ClassOID)
	if err != nil {
		t.Fatal(err)
	}
	if err := finalRB.Validate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := finalRB.Install(); err != nil {
		t.Fatal(err)
	}
	for _, def := range pgcatalog.CatalogIndexesOf(pgcatalog.ClassOID) {
		root, err := finalRB.Cell().Root(ctx, def.IndexOID)
		if err != nil {
			t.Fatal(err)
		}
		assertRootMatchesAuthority(t, e, finalRB.Cell(), def, root)
	}
}
