package catalogindexes_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func captureCatalogSource(t testing.TB, e *core.Engine, op *session.Operation, q string) (*exec.Source, func()) {
	t.Helper()
	ast := enginetest.Statement(t, q)
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = scope.Describe(ast); err != nil {
		scope.Finish(err)
		t.Fatal(err)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var bound analyze.Binding
	if err == nil {
		bound, err = core.Describe(op.Ctx, e.AnalysisHost(op), ast, auth, scope.LockedRef, scope.Input, nil, &scope.QueryLockAdmission)
	}
	var source *exec.Source
	if err == nil {
		source, err = e.CaptureQuerySourcesForInvokerRelock(scope, bound.QuerySources, false, authorization.PrincipalRef{}, plan.RowMark{}, scope.QueryLockContext)
	}
	e.Mu.Unlock()
	if err == nil {
		err = exec.SelectQuerySources(op.Ctx, source)
	}
	if err != nil {
		scope.Finish(err)
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		source.Close()
		if err := scope.Finish(nil); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(release)
	return source, release
}

func captureImplicitCatalogCell(t testing.TB, e *core.Engine, q string) (*index.CatalogCell, [][]sqltype.Value) {
	t.Helper()
	op, done, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	src, release := captureCatalogSource(t, e, op, q)
	cell, _ := src.CatalogRoots.(*index.CatalogCell)
	rows := src.Anonymous
	release()
	return cell, rows
}

func captureSessionCatalogCell(t testing.TB, e *core.Engine, s *session.Session, q string) *index.CatalogCell {
	t.Helper()
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	src, release := captureCatalogSource(t, e, op, q)
	cell, _ := src.CatalogRoots.(*index.CatalogCell)
	release()
	return cell
}

func TestCatalogIndexFrontierMemo(t *testing.T) {
	e := engine.New()
	ctx := context.Background()

	// Same published key -> same cell pointer across statements.
	cell1, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace")
	cell2, _ := captureImplicitCatalogCell(t, e, "SELECT nspname FROM pg_namespace")
	if cell1 == nil || !cell1.Served || cell1 != cell2 {
		t.Fatalf("unchanged published key did not share cell: %p vs %p", cell1, cell2)
	}

	// DDL -> new frontier and new cell.
	enginetest.Run(t, e, "CREATE TABLE sir_memo_t(a int)")
	cell3, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace")
	if cell3 == nil || cell3 == cell1 || cell3.Generation == cell1.Generation {
		t.Fatalf("DDL did not advance frontier cell: %p vs %p", cell3, cell1)
	}

	// DML on a user table and ANALYZE -> same frontier (pg_class/pg_database not served).
	enginetest.Run(t, e, "INSERT INTO sir_memo_t VALUES (1), (2)")
	enginetest.Run(t, e, "ANALYZE sir_memo_t")
	cell4, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace")
	if cell4 != cell3 {
		t.Fatalf("DML/ANALYZE invalidated served frontier cell: %p vs %p", cell4, cell3)
	}

	// Journal-private DDL -> journal memo cell distinct from published and reused in-tx.
	pubType, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_type")
	if pubType == nil {
		t.Fatal("pg_type must be served")
	}
	txSess := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, txSess, "BEGIN")
	enginetest.SessionSQL(t, txSess, "CREATE TABLE sir_memo_tx(a int)")
	priv1 := captureSessionCatalogCell(t, e, txSess, "SELECT oid FROM pg_type")
	priv2 := captureSessionCatalogCell(t, e, txSess, "SELECT typname FROM pg_type")
	if priv1 == nil || priv1 == pubType || priv2 != priv1 {
		t.Fatalf("journal-private memo mismatch: pub=%p priv1=%p priv2=%p", pubType, priv1, priv2)
	}
	// Peer outside the transaction still sees the published cell.
	if peerType, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_type"); peerType != pubType {
		t.Fatalf("peer saw private cell: %p vs %p", peerType, pubType)
	}

	// SAVEPOINT + DDL + ROLLBACK TO SAVEPOINT -> key mismatch -> distinct private cell.
	enginetest.SessionSQL(t, txSess, "SAVEPOINT sp1")
	enginetest.SessionSQL(t, txSess, "CREATE TABLE sir_memo_sp(a int)")
	privSP := captureSessionCatalogCell(t, e, txSess, "SELECT oid FROM pg_type")
	if privSP == nil || privSP == priv1 {
		t.Fatalf("savepoint DDL did not advance journal memo: %p vs %p", privSP, priv1)
	}
	enginetest.SessionSQL(t, txSess, "ROLLBACK TO SAVEPOINT sp1")
	privAfterRB := captureSessionCatalogCell(t, e, txSess, "SELECT oid FROM pg_type")
	if privAfterRB == nil || privAfterRB == privSP {
		t.Fatalf("ROLLBACK TO SAVEPOINT reused rolled-back private cell: %p vs %p", privAfterRB, privSP)
	}
	enginetest.SessionSQL(t, txSess, "ROLLBACK")

	// Reset -> new frontier; old retained cell remains readable.
	oldRoot, err := cell4.Root(ctx, 2684)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Reset(ctx, e); err != nil {
		t.Fatal(err)
	}
	afterReset, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_namespace")
	if afterReset == nil || afterReset == cell4 {
		t.Fatalf("Reset did not produce a new frontier cell: %p vs %p", afterReset, cell4)
	}
	stillOld, err := cell4.Root(ctx, 2684)
	if err != nil || stillOld != oldRoot {
		t.Fatalf("old retained cell not readable after Reset: root=%p old=%p err=%v", stillOld, oldRoot, err)
	}
	pubName := sqltype.String(cell4.Source.Columns[1].Usage.Type, "public")
	if pos, ok, err := cell4.Probe(ctx, []int{1}, []sqltype.Value{pubName}); err != nil || !ok || len(pos) != 1 {
		t.Fatalf("old retained cell probe after Reset: ok=%v pos=%v err=%v", ok, pos, err)
	}

	// Served set must match plan §2.4 exactly (37 catalogs).
	wantServed := []ids.OID{
		826, 1213, 1247, 1249, 1255, 2600, 2601, 2602, 2603, 2604, 2605, 2606, 2607,
		2608, 2610, 2611, 2612, 2615, 2616, 2617, 2618, 2753, 2995, 3350, 3381, 3394,
		3456, 3466, 3501, 3541, 3576, 3596, 3600, 3601, 3602, 3603, 3764,
	}
	view := e.CatalogRead()
	seenParents := make(map[ids.OID]bool)
	var gotServed []ids.OID
	for d := range pgcatalog.CatalogIndexDefinitions() {
		if seenParents[d.ParentOID] {
			continue
		}
		seenParents[d.ParentOID] = true
		rel, ok := view.Relation(relationAddress(d.ParentOID))
		if !ok {
			t.Fatalf("missing catalog relation %d", d.ParentOID)
		}
		cell, rows := captureImplicitCatalogCell(t, e, `SELECT * FROM pg_catalog."`+rel.Name()+`"`)
		if cell != nil {
			if !cell.Served || !cell.Covers(rows) {
				t.Fatalf("served catalog %s (%d): Served=%v Covers=%v", rel.Name(), d.ParentOID, cell.Served, cell.Covers(rows))
			}
			gotServed = append(gotServed, d.ParentOID)
		}
	}
	slices.Sort(gotServed)
	if !slices.Equal(gotServed, wantServed) {
		t.Fatalf("served catalog set mismatch:\ngot:  %v\nwant: %v", gotServed, wantServed)
	}
}

// blockingBuildContext deterministically pauses inside BuildCatalogRoot on the
// target Err() call without sleeps, signaling entered and waiting on release or
// cancellation of the base context.
type blockingBuildContext struct {
	context.Context
	pauseAt  int64
	calls    atomic.Int64
	entered  chan struct{}
	enterOne sync.Once
	release  <-chan struct{}
}

func (c *blockingBuildContext) Err() error {
	n := c.calls.Add(1)
	if n == c.pauseAt {
		c.enterOne.Do(func() { close(c.entered) })
		select {
		case <-c.release:
		case <-c.Context.Done():
		}
	}
	return c.Context.Err()
}

// waiterNotifyContext signals parked the moment select evaluates ctx.Done().
type waiterNotifyContext struct {
	context.Context
	parked chan struct{}
	once   sync.Once
}

func (c *waiterNotifyContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.parked) })
	return c.Context.Done()
}

// countingCancelContext cancels itself once Err() has been called limit times.
type countingCancelContext struct {
	context.Context
	cancel context.CancelFunc
	limit  int64
	calls  atomic.Int64
}

func newCountingCancelContext(parent context.Context, limit int64) *countingCancelContext {
	base, cancel := context.WithCancel(parent)
	return &countingCancelContext{Context: base, cancel: cancel, limit: limit}
}

func (c *countingCancelContext) Err() error {
	n := c.calls.Add(1)
	if c.limit > 0 && n >= c.limit {
		c.cancel()
	}
	return c.Context.Err()
}

func coldNamespaceCell(t testing.TB, e *core.Engine) (*index.CatalogCell, catalog.Read, *catalog.Relation, []*catalog.Relation) {
	t.Helper()
	rb, err := e.PrepareCatalogIndexRebuild(context.Background(), 2615)
	if err != nil {
		t.Fatal(err)
	}
	defer rb.Discard()
	view := e.CatalogRead()
	src, _ := view.Relation(relationAddress(2615))
	idx1, _ := view.Relation(relationAddress(2684))
	idx2, _ := view.Relation(relationAddress(2685))
	indexes := []*catalog.Relation{idx1, idx2}
	return index.NewCatalogCell(view, src, indexes, rb.Cell().Rows, true), view, src, indexes
}

func TestCatalogIndexFrontierSingleFlight(t *testing.T) {
	e := engine.New()
	ctx := context.Background()

	// 1. N goroutines probe a cold cell -> single build, identical Serial.
	cell, view, src, indexes := coldNamespaceCell(t, e)
	entered := make(chan struct{})
	release := make(chan struct{})
	leadCtx := &blockingBuildContext{Context: ctx, pauseAt: 2, entered: entered, release: release}

	const waiters = 8
	roots := make([]*index.CatalogRoot, waiters+1)
	errs := make([]error, waiters+1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		roots[0], errs[0] = cell.Root(leadCtx, 2684)
	}()
	<-entered
	parked := make([]chan struct{}, waiters)
	for i := range waiters {
		parked[i] = make(chan struct{})
		wCtx := &waiterNotifyContext{Context: ctx, parked: parked[i]}
		wg.Add(1)
		go func(idx int, wc context.Context) {
			defer wg.Done()
			roots[idx+1], errs[idx+1] = cell.Root(wc, 2684)
		}(i, wCtx)
	}
	for _, ch := range parked {
		<-ch
	}
	close(release)
	wg.Wait()
	for i, err := range errs {
		if err != nil || roots[i] == nil {
			t.Fatalf("goroutine %d: root=%p err=%v", i, roots[i], err)
		}
		if roots[i] != roots[0] || roots[i].Serial != roots[0].Serial {
			t.Fatalf("goroutine %d: root=%p serial=%d want=%p/%d", i, roots[i], roots[i].Serial, roots[0], roots[0].Serial)
		}
	}

	// 2. Canceled waiter returns context.Canceled while leader publishes.
	cell2, _, _, _ := coldNamespaceCell(t, e)
	entered2 := make(chan struct{})
	release2 := make(chan struct{})
	leadCtx2 := &blockingBuildContext{Context: ctx, pauseAt: 2, entered: entered2, release: release2}
	var leadRoot2 *index.CatalogRoot
	var leadErr2 error
	wg.Add(1)
	go func() {
		defer wg.Done()
		leadRoot2, leadErr2 = cell2.Root(leadCtx2, 2684)
	}()
	<-entered2
	wBase, wCancel := context.WithCancel(ctx)
	wParked := make(chan struct{})
	wCtx := &waiterNotifyContext{Context: wBase, parked: wParked}
	wDone := make(chan error, 1)
	go func() {
		r, err := cell2.Root(wCtx, 2684)
		if r != nil {
			wDone <- errors.New("canceled waiter received non-nil root")
			return
		}
		wDone <- err
	}()
	<-wParked
	wCancel()
	if err := <-wDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter err = %v", err)
	}
	close(release2)
	wg.Wait()
	if leadErr2 != nil || leadRoot2 == nil {
		t.Fatalf("leader failed after waiter canceled: root=%p err=%v", leadRoot2, leadErr2)
	}
	if cached, err := cell2.Root(ctx, 2684); err != nil || cached != leadRoot2 {
		t.Fatalf("cached root after leader publish: %p vs %p err=%v", cached, leadRoot2, err)
	}

	// 3. Canceled leader -> active waiter becomes next leader and publishes.
	cell3, _, _, _ := coldNamespaceCell(t, e)
	entered3 := make(chan struct{})
	release3 := make(chan struct{})
	lBase3, lCancel3 := context.WithCancel(ctx)
	leadCtx3 := &blockingBuildContext{Context: lBase3, pauseAt: 2, entered: entered3, release: release3}
	var leadErr3, waitErr3 error
	var waitRoot3 *index.CatalogRoot
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, leadErr3 = cell3.Root(leadCtx3, 2684)
	}()
	<-entered3
	wParked3 := make(chan struct{})
	go func() {
		defer wg.Done()
		waitRoot3, waitErr3 = cell3.Root(&waiterNotifyContext{Context: ctx, parked: wParked3}, 2684)
	}()
	<-wParked3
	lCancel3()
	close(release3)
	wg.Wait()
	if !errors.Is(leadErr3, context.Canceled) {
		t.Fatalf("canceled leader err = %v", leadErr3)
	}
	if waitErr3 != nil || waitRoot3 == nil {
		t.Fatalf("takeover waiter failed: root=%p err=%v", waitRoot3, waitErr3)
	}
	if cached, err := cell3.Root(ctx, 2684); err != nil || cached != waitRoot3 {
		t.Fatalf("cached root after takeover: %p vs %p err=%v", cached, waitRoot3, err)
	}

	// 4. Failing build (23505) is returned to flight participants, never stored.
	dupRows := slices.Clone(cell.Rows)
	var dup []sqltype.Value
	for _, row := range dupRows {
		if name, err := row[1].Text(); err == nil && name == "public" {
			dup = slices.Clone(row)
			break
		}
	}
	fakeOID, err := sqltype.OIDValue(src.Columns[0].Usage.Type, 99998)
	if err != nil {
		t.Fatal(err)
	}
	dup[0] = fakeOID
	dupRows = append(dupRows, dup)
	badCell := index.NewCatalogCell(view, src, indexes, dupRows, true)

	entered4 := make(chan struct{})
	release4 := make(chan struct{})
	leadCtx4 := &blockingBuildContext{Context: ctx, pauseAt: 2, entered: entered4, release: release4}
	var badErr1, badErr2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, badErr1 = badCell.Root(leadCtx4, 2684)
	}()
	<-entered4
	wParked4 := make(chan struct{})
	go func() {
		defer wg.Done()
		_, badErr2 = badCell.Root(&waiterNotifyContext{Context: ctx, parked: wParked4}, 2684)
	}()
	<-wParked4
	close(release4)
	wg.Wait()
	for i, berr := range []error{badErr1, badErr2} {
		var diag *sqlstate.Error
		if !errors.As(berr, &diag) || diag.Code != "23505" {
			t.Fatalf("flight participant %d err = %v, want 23505", i, berr)
		}
	}
	// Next call rebuilds (counting context observes multiple Err() calls inside BuildCatalogRoot).
	countCtx := newCountingCancelContext(ctx, 0)
	defer countCtx.cancel()
	_, err = badCell.Root(countCtx, 2684)
	var diag *sqlstate.Error
	if !errors.As(err, &diag) || diag.Code != "23505" || countCtx.calls.Load() < 3 {
		t.Fatalf("retry after failed build: err=%v calls=%d", err, countCtx.calls.Load())
	}
}
