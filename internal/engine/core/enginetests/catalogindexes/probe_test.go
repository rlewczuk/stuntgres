package catalogindexes_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func captureQueryAndSource(t testing.TB, e *core.Engine, q string) (*plan.Query, *exec.Source, func()) {
	t.Helper()
	op, done, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ast := enginetest.Statement(t, q)
	scope, err := e.StartStatement(op)
	if err != nil {
		done()
		t.Fatal(err)
	}
	if _, err = scope.Describe(ast); err != nil {
		scope.Finish(err)
		done()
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
		done()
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
		done()
	}
	t.Cleanup(release)
	return bound.Query, source, release
}

func openFilterStage(t testing.TB, query *plan.Query, source *exec.Source, params []sqltype.Value) (exec.Stage, error) {
	t.Helper()
	filter := exec.HashQueryFilter(query.Root)
	if filter == nil {
		t.Fatal("query has no top-level filter")
	}
	exec.AdmitScan(query.Root, source)
	state := &exec.State{Source: source, Parameters: params, HashFilter: filter, Frame: query.Root.(*plan.ProjectNode).Frame}
	if scope := core.ScopeOf(source.LiveHost()); scope != nil {
		state.Input, state.Output = scope.Input, scope.Output
	}
	return exec.OpenNode(context.Background(), state, filter)
}

func mustRoot(t testing.TB, cell *index.CatalogCell, idx ids.OID) *index.CatalogRoot {
	t.Helper()
	r, err := cell.Root(context.Background(), idx)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func drainQueryFilter(t testing.TB, query *plan.Query, source *exec.Source, params []sqltype.Value, wantKeyed bool) ([][]sqltype.Value, []int, error) {
	t.Helper()
	stage, err := openFilterStage(t, query, source, params)
	if err != nil {
		return nil, nil, err
	}
	defer stage.Close()
	if (stage.HashCandidates != nil) != wantKeyed {
		t.Fatalf("filter keyed = %v, want %v", stage.HashCandidates != nil, wantKeyed)
	}
	var occ []int
	if stage.HashCandidates != nil {
		occ = slices.Clone(stage.HashCandidates.Occurrences)
	}
	if err := stage.Drain(context.Background()); err != nil {
		return nil, occ, err
	}
	rows := make([][]sqltype.Value, stage.Count())
	for i := range rows {
		rows[i] = slices.Clone(stage.Source.Row(stage.Index(i)))
	}
	return rows, occ, nil
}

func installCatalogRebuild(t testing.TB, e *core.Engine, oid ids.OID) *core.CatalogIndexRebuild {
	t.Helper()
	ctx := context.Background()
	rb, err := e.PrepareCatalogIndexRebuild(ctx, oid)
	if err == nil {
		err = rb.Validate(ctx)
	}
	if err == nil {
		err = rb.Install()
	}
	if err != nil {
		t.Fatal(err)
	}
	return rb
}

func catalogRelationAndIndexes(e *core.Engine, oid ids.OID) (catalog.Read, *catalog.Relation, []*catalog.Relation) {
	view := e.CatalogRead()
	src, _ := view.Relation(relationAddress(oid))
	defs := pgcatalog.CatalogIndexesOf(oid)
	indexes := make([]*catalog.Relation, len(defs))
	for i, d := range defs {
		indexes[i], _ = view.Relation(relationAddress(d.IndexOID))
	}
	return view, src, indexes
}

func preparedSessionQuery(t testing.TB, e *core.Engine, s *session.Session, ast parser.Statement, desc *core.Description, args ...any) [][]driver.Value {
	t.Helper()
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	scope.Expected = desc
	r, err := scope.Execute(ast, len(args), func(ctx context.Context, p analyze.ParameterInfo, dst []sqltype.Value, input sqltype.InputEnvironment) error {
		for i, a := range args {
			var text string
			switch v := a.(type) {
			case string:
				text = v
			case int64:
				text = strconv.FormatInt(v, 10)
			default:
				t.Fatalf("unsupported prepared test arg %T", a)
			}
			val, convErr := p.Types[i].Type.InputWithEnvironment(ctx, text, -1, input)
			if convErr != nil {
				return convErr
			}
			dst[i] = val
		}
		return nil
	})
	if err = scope.Finish(err); err != nil {
		t.Fatal(err)
	}
	return enginetest.Tuples(r)
}

func oidValue(t testing.TB, typ *sqltype.Descriptor, n uint32) sqltype.Value {
	t.Helper()
	v, err := sqltype.OIDValue(typ, n)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCatalogIndexProbeConsumption(t *testing.T) {
	e := engine.New()
	populateRootFixture(t, e)
	ctx := context.Background()

	oidType := enginetest.Usage(e, sqltype.Oid).Type
	nameType := enginetest.Usage(e, sqltype.Name).Type
	oidVecType := enginetest.Usage(e, sqltype.OidVector).Type

	// (a) Seam Install for pg_namespace: query source reuses rebuild.Cell() and its Rows.
	rb := installCatalogRebuild(t, e, 2615)
	query, source, release := captureQueryAndSource(t, e, "SELECT oid FROM pg_namespace WHERE nspname=$1")
	if source.CatalogRoots != rb.Cell() {
		t.Fatalf("pg_namespace source cell = %p, want %p", source.CatalogRoots, rb.Cell())
	}
	if len(source.Anonymous) != len(rb.Cell().Rows) || &source.Anonymous[0] != &rb.Cell().Rows[0] {
		t.Fatal("pg_namespace Anonymous is not backed by rebuild.Cell().Rows")
	}
	rows, _, err := drainQueryFilter(t, query, source, []sqltype.Value{sqltype.String(nameType, "public")}, true)
	if err != nil || len(rows) != 1 {
		t.Fatalf("pg_namespace public probe: len=%d err=%v", len(rows), err)
	}
	if got, err := rows[0][0].OID(); err != nil || got != uint32(ids.PublicNamespaceOID) {
		t.Fatalf("pg_namespace public oid = %d (err %v), want %d", got, err, ids.PublicNamespaceOID)
	}
	if nullRows, nullOcc, err := drainQueryFilter(t, query, source, []sqltype.Value{sqltype.Null(nameType)}, true); err != nil || len(nullRows) != 0 || len(nullOcc) != 0 {
		t.Fatalf("NULL probe expected empty candidates, got rows=%d occ=%v err=%v", len(nullRows), nullOcc, err)
	}

	// (b) Corrupted cell with duplicated 'public' under a new OID (99991):
	// nspname='public' raises 23505 (scan would return two rows), while oid=99991
	// returns the appended row directly through pg_namespace_oid_index.
	view, nsSource, nsIndexes := catalogRelationAndIndexes(e, 2615)
	corruptRows := slices.Clone(rb.Cell().Rows)
	pubIdx := slices.IndexFunc(corruptRows, func(r []sqltype.Value) bool {
		s, err := r[1].Text()
		return err == nil && s == "public"
	})
	if pubIdx < 0 {
		t.Fatal("missing public row in pg_namespace")
	}
	publicRow := slices.Clone(corruptRows[pubIdx])
	publicRow[0] = oidValue(t, oidType, 99991)
	corruptCell := index.NewCatalogCell(view, nsSource, nsIndexes, append(corruptRows, publicRow), true)

	corruptNameSrc := *source
	corruptNameSrc.Anonymous, corruptNameSrc.CatalogRoots = corruptCell.Rows, corruptCell
	if _, _, err := drainQueryFilter(t, query, &corruptNameSrc, []sqltype.Value{sqltype.String(nameType, "public")}, true); err == nil {
		t.Fatal("corrupted duplicate nspname='public' succeeded; expected 23505")
	} else {
		var sqlErr *sqlstate.Error
		if !errors.As(err, &sqlErr) || sqlErr.Code != "23505" || !strings.Contains(sqlErr.Message, "pg_namespace_nspname_index") {
			t.Fatalf("corrupted duplicate nspname error = %v, want 23505 pg_namespace_nspname_index", err)
		}
	}
	release()

	oidQuery, oidSrc, oidRelease := captureQueryAndSource(t, e, "SELECT oid, nspname FROM pg_namespace WHERE oid=$1")
	corruptOIDSrc := *oidSrc
	corruptOIDSrc.Anonymous, corruptOIDSrc.CatalogRoots = corruptCell.Rows, corruptCell
	oidRows, _, err := drainQueryFilter(t, oidQuery, &corruptOIDSrc, []sqltype.Value{oidValue(t, oidType, 99991)}, true)
	oidRelease()
	if err != nil || len(oidRows) != 1 {
		t.Fatalf("corrupted cell oid=99991: len=%d err=%v", len(oidRows), err)
	}
	if got, err := oidRows[0][0].OID(); err != nil || got != 99991 {
		t.Fatalf("corrupted cell oid=99991 returned oid=%d err=%v", got, err)
	}

	// (c) pg_proc oidvector overload selection via (proname, proargtypes, pronamespace).
	procQuery, procSrc, procRelease := captureQueryAndSource(t, e, "SELECT oid FROM pg_proc WHERE proname=$1 AND proargtypes=$2 AND pronamespace=11")
	for _, tc := range []struct {
		vec  string
		want uint32
	}{{"23", 1397}, {"20", 1396}} {
		argVec, err := oidVecType.Input(ctx, tc.vec, -1)
		if err != nil {
			t.Fatal(err)
		}
		gotRows, _, err := drainQueryFilter(t, procQuery, procSrc, []sqltype.Value{sqltype.String(nameType, "abs"), argVec}, true)
		if err != nil || len(gotRows) != 1 {
			t.Fatalf("pg_proc overload probe want=%d: len=%d err=%v", tc.want, len(gotRows), err)
		}
		if got, err := gotRows[0][0].OID(); err != nil || got != tc.want {
			t.Fatalf("pg_proc overload oid = %d (err %v), want %d", got, err, tc.want)
		}
	}
	procRelease()

	// (d) pg_depend nonunique (classid, objid) prefix returns every duplicate in ascending row order.
	depQuery, depSrc, depRelease := captureQueryAndSource(t, e, "SELECT classid, objid, objsubid, refclassid, refobjid FROM pg_depend WHERE classid=$1 AND objid=$2")
	type depKey struct{ classID, objID uint32 }
	counts := make(map[depKey][]int)
	var dupKey depKey
	for i, r := range depSrc.Anonymous {
		cid, _ := r[0].OID()
		oid, _ := r[1].OID()
		k := depKey{cid, oid}
		counts[k] = append(counts[k], i)
		if len(counts[k]) >= 2 && dupKey == (depKey{}) {
			dupKey = k
		}
	}
	if dupKey == (depKey{}) {
		t.Fatal("expected duplicate (classid, objid) key in pg_depend")
	}
	wantPos := counts[dupKey]
	depRows, depOcc, err := drainQueryFilter(t, depQuery, depSrc, []sqltype.Value{oidValue(t, oidType, dupKey.classID), oidValue(t, oidType, dupKey.objID)}, true)
	depRelease()
	if err != nil || !slices.Equal(depOcc, wantPos) || len(depRows) != len(wantPos) {
		t.Fatalf("pg_depend prefix: occ=%v len=%d want=%v err=%v", depOcc, len(depRows), wantPos, err)
	}

	// (e) pg_type.typrelid uses D8 non-leading oid column fallback.
	parentOID := uint32(enginetest.RoleTableRef(t, e, "sir_dep_parent").Address.ObjectID)
	typeQuery, typeSrc, typeRelease := captureQueryAndSource(t, e, "SELECT typname FROM pg_type WHERE typrelid=$1")
	typeRows, _, err := drainQueryFilter(t, typeQuery, typeSrc, []sqltype.Value{oidValue(t, oidType, parentOID)}, true)
	typeRelease()
	if err != nil || len(typeRows) != 1 {
		t.Fatalf("pg_type typrelid probe: len=%d err=%v", len(typeRows), err)
	}
	if name, err := typeRows[0][1].Text(); err != nil || name != "sir_dep_parent" {
		t.Fatalf("pg_type typrelid typname = %q err=%v", name, err)
	}

	// (f) Failing conjunct and non-index collation fall back cleanly to full scan.
	failQuery, failSrc, failRelease := captureQueryAndSource(t, e, "SELECT proname FROM pg_proc WHERE 1/pronargs=1 AND oid='upper(text)'::regprocedure::oid")
	_, _, drainErr := drainQueryFilter(t, failQuery, failSrc, nil, false)
	failRelease()
	var divErr *sqlstate.Error
	if !errors.As(drainErr, &divErr) || divErr.Code != "22012" {
		t.Fatalf("failing conjunct error = %v, want 22012", drainErr)
	}

	collQuery, collSrc, collRelease := captureQueryAndSource(t, e, `SELECT oid FROM pg_namespace WHERE nspname COLLATE "POSIX" = 'public'`)
	collRows, _, err := drainQueryFilter(t, collQuery, collSrc, nil, false)
	collRelease()
	if err != nil || len(collRows) != 1 {
		t.Fatalf("collation fallback drain: len=%d err=%v", len(collRows), err)
	}
}

func TestCatalogIndexClassProbeConsumption(t *testing.T) {
	e := engine.New()
	ctx := context.Background()
	enginetest.Run(t, e, "CREATE TABLE sir_t(a int)")

	oidType := enginetest.Usage(e, sqltype.Oid).Type
	nameType := enginetest.Usage(e, sqltype.Name).Type
	sirOID := uint32(enginetest.RoleTableRef(t, e, "sir_t").Address.ObjectID)

	// (a) Seam Install for pg_class: direct/prepared probes reuse installed cell & Serials.
	rb := installCatalogRebuild(t, e, pgcatalog.ClassOID)
	installedOIDRoot, installedNameRoot := mustRoot(t, rb.Cell(), 2662), mustRoot(t, rb.Cell(), 2663)
	for _, tc := range []struct {
		q    string
		args []any
	}{
		{"SELECT relname FROM pg_class WHERE oid = $1", []any{int64(sirOID)}},
		{"SELECT relname FROM pg_class WHERE relname = $1 AND relnamespace = $2", []any{"sir_t", int64(ids.PublicNamespaceOID)}},
		{"SELECT relname FROM pg_class WHERE relname = $1", []any{"sir_t"}},
	} {
		if got := enginetest.Tuples(enginetest.Run(t, e, tc.q, tc.args...)); len(got) != 1 || got[0][0] != "sir_t" {
			t.Fatalf("direct pg_class probe %q = %v", tc.q, got)
		}
	}
	sess := enginetest.StartSession(t, e, nil)
	oidAST, oidDesc := enginetest.PreparedDescription(t, e, sess, "SELECT relname FROM pg_class WHERE oid = $1")
	nameAST, nameDesc := enginetest.PreparedDescription(t, e, sess, "SELECT relname FROM pg_class WHERE relname = $1 AND relnamespace = $2")
	if got := preparedSessionQuery(t, e, sess, oidAST, &oidDesc, int64(sirOID)); len(got) != 1 || got[0][0] != "sir_t" {
		t.Fatalf("prepared oid probe = %v", got)
	}
	if got := preparedSessionQuery(t, e, sess, nameAST, &nameDesc, "sir_t", int64(ids.PublicNamespaceOID)); len(got) != 1 || got[0][0] != "sir_t" {
		t.Fatalf("prepared (relname, relnamespace) probe = %v", got)
	}
	e.Mu.Lock()
	frontierBefore := e.CatalogIndexes
	cellAfterProbes := frontierBefore.CellLocked(pgcatalog.ClassOID, nil, nil)
	e.Mu.Unlock()
	if cellAfterProbes != rb.Cell() {
		t.Fatalf("frontier pg_class cell changed: %p vs installed %p", cellAfterProbes, rb.Cell())
	}
	if rOID, rName := mustRoot(t, cellAfterProbes, 2662), mustRoot(t, cellAfterProbes, 2663); rOID.Serial != installedOIDRoot.Serial || rName.Serial != installedNameRoot.Serial {
		t.Fatalf("pg_class roots rebuilt: %d/%d vs %d/%d", rOID.Serial, rName.Serial, installedOIDRoot.Serial, installedNameRoot.Serial)
	}
	if classCell, _ := captureImplicitCatalogCell(t, e, "SELECT oid FROM pg_class WHERE oid = 1259"); classCell != nil {
		t.Fatal("pg_class must never attach CatalogRoots to exec.Source")
	}
	sirPrefix := []sqltype.Value{sqltype.String(nameType, "sir_t"), oidValue(t, oidType, uint32(ids.PublicNamespaceOID))}
	if directKeep, err := catalogrt.ClassKeyKeep(ctx, rb.Cell(), 2663, sirPrefix); err != nil || directKeep.Column != 0 || directKeep.Test == nil ||
		!directKeep.Test(oidValue(t, oidType, sirOID)) || directKeep.Test(oidValue(t, oidType, uint32(pgcatalog.ClassOID))) || directKeep.Test(sqltype.Null(oidType)) {
		t.Fatalf("direct ClassKeyKeep mismatch: keep=%+v err=%v", directKeep, err)
	}

	// (b) Corrupted pg_class cells via index.NewCatalogCell.
	view, classSource, classIndexes := catalogRelationAndIndexes(e, pgcatalog.ClassOID)
	sirRowIdx := slices.IndexFunc(rb.Cell().Rows, func(r []sqltype.Value) bool {
		id, err := r[0].OID()
		return err == nil && id == sirOID
	})
	if sirRowIdx < 0 {
		t.Fatal("sir_t missing from pg_class cell rows")
	}
	dupRow := slices.Clone(rb.Cell().Rows[sirRowIdx])
	dupRow[0] = oidValue(t, oidType, 99992)
	dupCell := index.NewCatalogCell(view, classSource, classIndexes, append(slices.Clone(rb.Cell().Rows), dupRow), false)
	if _, err := catalogrt.ClassKeyKeep(ctx, dupCell, 2663, sirPrefix); err == nil {
		t.Fatal("duplicate (relname, relnamespace) cell succeeded; expected 23505")
	} else {
		var sqlErr *sqlstate.Error
		if !errors.As(err, &sqlErr) || sqlErr.Code != "23505" || sqlErr.Message != `could not create unique index "pg_class_relname_nsp_index"` {
			t.Fatalf("duplicate pg_class error = %v", err)
		}
	}
	if oidKeep, err := catalogrt.ClassKeyKeep(ctx, dupCell, 2662, []sqltype.Value{oidValue(t, oidType, sirOID)}); err != nil || !oidKeep.Test(oidValue(t, oidType, sirOID)) || oidKeep.Test(oidValue(t, oidType, 99992)) {
		t.Fatalf("dupCell oid Keep mismatch: err=%v", err)
	}
	subRows := slices.Clone(rb.Cell().Rows)
	subRow := slices.Clone(subRows[sirRowIdx])
	subRow[0] = oidValue(t, oidType, 99993)
	subRows[sirRowIdx] = subRow
	subCell := index.NewCatalogCell(view, classSource, classIndexes, subRows, false)
	if subKeep, err := catalogrt.ClassKeyKeep(ctx, subCell, 2663, sirPrefix); err != nil || subKeep.Test(oidValue(t, oidType, sirOID)) || !subKeep.Test(oidValue(t, oidType, 99993)) {
		t.Fatalf("substituted-oid Keep did not follow root: err=%v", err)
	}
	if nullKeep, err := catalogrt.ClassKeyKeep(ctx, rb.Cell(), 2662, []sqltype.Value{sqltype.Null(oidType)}); err != nil || nullKeep.Test(oidValue(t, oidType, sirOID)) {
		t.Fatalf("NULL prefix Keep should be empty: err=%v", err)
	}

	// (c) Runtime freshness: INSERT + ANALYZE updates reltuples while frontier & root Serial stay unchanged.
	enginetest.Run(t, e, "INSERT INTO sir_t VALUES (1), (2), (3), (4), (5)")
	enginetest.Run(t, e, "ANALYZE sir_t")
	res := enginetest.Run(t, e, "SELECT reltuples FROM pg_class WHERE oid = $1", int64(sirOID))
	row := make([]sqltype.Value, 1)
	if ok, err := res.Rows.Next(ctx, row); err != nil || !ok {
		t.Fatalf("reltuples probe: ok=%v err=%v", ok, err)
	}
	if tuples, err := row[0].Float(); err != nil || tuples != 5 {
		t.Fatalf("reltuples after ANALYZE = %v (err %v), want 5", tuples, err)
	}
	e.Mu.Lock()
	frontierAfter := e.CatalogIndexes
	cellAfterAnalyze := frontierAfter.CellLocked(pgcatalog.ClassOID, nil, nil)
	e.Mu.Unlock()
	if frontierAfter != frontierBefore || cellAfterAnalyze != rb.Cell() {
		t.Fatalf("INSERT+ANALYZE changed pg_class frontier/cell: %p/%p vs %p/%p", frontierAfter, cellAfterAnalyze, frontierBefore, rb.Cell())
	}
	if rOIDAfter := mustRoot(t, cellAfterAnalyze, 2662); rOIDAfter.Serial != installedOIDRoot.Serial {
		t.Fatalf("INSERT+ANALYZE rebuilt pg_class root: %d vs %d", rOIDAfter.Serial, installedOIDRoot.Serial)
	}

	// (d) Uncovered key (relkind='r') and non-index / indeterminate collation fall back with no root build.
	enginetest.Run(t, e, "CREATE TABLE sir_fb(a int)")
	for _, q := range []string{
		"SELECT relname FROM pg_class WHERE relkind = 'r'",
		`SELECT relname FROM pg_class WHERE relname COLLATE "POSIX" = 'sir_fb'`,
		`SELECT relname FROM pg_class WHERE relname COLLATE "pg_unicode_fast" = 'sir_fb'`,
	} {
		got := enginetest.Tuples(enginetest.Run(t, e, q))
		if !slices.ContainsFunc(got, func(r []driver.Value) bool { return len(r) == 1 && r[0] == "sir_fb" }) {
			t.Fatalf("fallback query %q missed sir_fb: %v", q, got)
		}
		e.Mu.Lock()
		noCell := e.CatalogIndexes == nil ||
			e.CatalogIndexes.Key().State != e.Catalog.State ||
			e.CatalogIndexes.CellLocked(pgcatalog.ClassOID, nil, nil) == nil
		e.Mu.Unlock()
		if !noCell {
			t.Fatalf("fallback query %q unexpectedly created a pg_class frontier cell/root", q)
		}
	}
	boolType := enginetest.Usage(e, sqltype.Bool).Type
	okPred, err1 := sqltype.BindComparisonPredicate(sqltype.CompareEqual, nameType, nameType, boolType, nameType.Usage().Collation, false)
	indetPred, err2 := sqltype.BindComparisonPredicate(sqltype.CompareEqual, nameType, nameType, boolType, nameType.Usage().Collation, true)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	classRef := e.Catalog.Domain.Ref(e.CatalogRead().Epoch(), relationAddress(pgcatalog.ClassOID))
	colOrigin := classRef
	colOrigin.Address.SubID = 2
	colExpr := plan.ColumnExpr{Info: expr.Info{Usage: nameType.Usage()}, Origin: colOrigin, Scope: 1, Frame: 1, Slot: 1}
	litExpr := plan.LiteralExpr{Info: expr.Info{Usage: nameType.Usage()}, Value: sqltype.String(nameType, "sir_fb")}
	makeFilter := func(p sqltype.ComparisonPredicate) *plan.FilterNode {
		return &plan.FilterNode{
			Child:     &plan.SourceNode{Ref: classRef},
			Predicate: plan.ComparisonExpr{Info: expr.Info{Usage: boolType.Usage()}, Left: colExpr, Right: litExpr, Predicate: p, Operator: "="},
		}
	}
	if _, bnd := exec.CatalogSourceKeyValues(ctx, nil, sqltype.InputEnvironment{}, sqltype.OutputEnvironment{}, makeFilter(okPred), true, 0, classRef, []int{0, 1, 2}); len(bnd) != 3 || !bnd[1] {
		t.Fatalf("deterministic collation control rejected: %v", bnd)
	}
	if vals, bnd := exec.CatalogSourceKeyValues(ctx, nil, sqltype.InputEnvironment{}, sqltype.OutputEnvironment{}, makeFilter(indetPred), true, 0, classRef, []int{0, 1, 2}); vals != nil || bnd != nil {
		t.Fatalf("indeterminate collation admitted: %v %v", vals, bnd)
	}

	// (e) Concurrent CREATE/DROP TABLE sir_r vs pg_class relname='sir_r' probe loop (RACE=1, no sleeps).
	createStmt, dropStmt := enginetest.Statement(t, "CREATE TABLE sir_r(a int)"), enginetest.Statement(t, "DROP TABLE sir_r")
	probeStmt := enginetest.Statement(t, "SELECT oid::int8, relname FROM pg_class WHERE relname = 'sir_r'")
	start, writerDone := make(chan struct{}), make(chan struct{})
	errCh := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(writerDone)
		<-start
		for range 30 {
			if _, err := enginetest.Execute(e, ctx, createStmt, nil); err != nil {
				errCh <- err
				return
			}
			if _, err := enginetest.Execute(e, ctx, dropStmt, nil); err != nil {
				errCh <- err
				return
			}
		}
	})
	wg.Go(func() {
		<-start
		for probes := 0; ; probes++ {
			r, err := enginetest.Execute(e, ctx, probeStmt, nil)
			if err != nil {
				errCh <- err
				return
			}
			got := enginetest.Tuples(r)
			if len(got) > 1 || (len(got) == 1 && (got[0][0] == int64(0) || got[0][1] != "sir_r")) {
				errCh <- errors.New("pg_class probe returned invalid or foreign rows")
				return
			}
			select {
			case <-writerDone:
				if probes >= 30 {
					return
				}
			default:
			}
		}
	})
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}
