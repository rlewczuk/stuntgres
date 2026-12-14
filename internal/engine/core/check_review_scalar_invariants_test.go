package core_test

import (
	"bytes"
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqltype"
)

func TestCheckReviewScalarInquiryStoredInvariants(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(a OID CONSTRAINT c CHECK(col_description(a,1) IS NULL))")
	view := e.CatalogRead()
	ref := enginetest.CatalogRef(t, e, view, "t")
	relation := view.MustRelation(ref.Address)
	if !relation.Constraints.Check[0].CommentSnapshot {
		t.Fatal("bound inquiry lost snapshot demand")
	}
	badRelation := *relation
	badRelation.Constraints.Check = append([]catalog.CheckConstraint(nil), relation.Constraints.Check...)
	badRelation.Constraints.Check[0].CommentSnapshot = false
	if err := table.ValidateChecks(view, &badRelation, map[string]bool{}); err == nil {
		t.Fatal("invalid snapshot demand persisted")
	}
	inquiry := relation.Constraints.Check[0].Expression.(plan.NullTestExpr).Child.(functions.CommentInquiry)
	intType, ok := view.LookupType(sqltype.Int4)
	if !ok {
		t.Fatal("missing int4 type")
	}
	renderer := stored.ScalarRenderer{Owner: relation}
	if _, err := renderer.SQL(ctx, view, inquiry); err != nil {
		t.Fatal(err)
	}
	if _, err := stored.DefaultSQL(ctx, view, inquiry); err == nil {
		t.Fatal("DEFAULT admitted comment inquiry")
	}
	for _, test := range []struct {
		name   string
		change func(*functions.CommentInquiry)
	}{
		{"kind", func(n *functions.CommentInquiry) { n.Kind = functions.CommentInquiryKind(255) }},
		{"arity", func(n *functions.CommentInquiry) { n.Args = n.Args[:1] }},
		{"missing-child", func(n *functions.CommentInquiry) { n.Args[0] = nil }},
		{"argument-type", func(n *functions.CommentInquiry) { n.Args[0] = n.Args[1] }},
		{"result-type", func(n *functions.CommentInquiry) { n.Usage = intType.Usage() }},
		{"properties", func(n *functions.CommentInquiry) { n.Property.RowDependent = false }},
		{"foreign-origin", func(n *functions.CommentInquiry) {
			column := n.Args[0].(plan.ColumnExpr)
			column.Origin.Epoch++
			n.Args[0] = column
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			bad := inquiry
			bad.Args = append([]expr.Expr(nil), inquiry.Args...)
			test.change(&bad)
			if _, err := renderer.SQL(ctx, view, bad); err == nil {
				t.Fatal("malformed inquiry persisted")
			}
		})
	}
}

func TestCheckReviewScalarInquiryRowArgumentReplacement(t *testing.T) {
	coreParallel(t)
	for _, expr := range []string{"obj_description(a,'pg_class')", "obj_description(a)", "col_description(a,1)", "shobj_description(a,'pg_authid')"} {
		for _, self := range []bool{false, true} {
			name := "foreign/" + expr
			if self {
				name = "self/" + expr
			}
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				source := engine.New()
				s := enginetest.StartSession(t, source, nil)
				enginetest.SessionSQL(t, s, "CREATE TABLE t(a OID CONSTRAINT c CHECK("+expr+" IS NULL))")
				enginetest.SessionSQL(t, s, "INSERT INTO t VALUES(0)")
				before := source.CatalogRead()
				var dump bytes.Buffer
				if err := engine.Dump(ctx, source, &dump); err != nil {
					t.Fatal(err)
				}
				target := engine.New()
				peer := enginetest.StartSession(t, target, nil)
				if self {
					target, peer = source, s
				}
				enginetest.SessionSQL(t, peer, "CREATE TEMP SEQUENCE kept START 30")
				enginetest.SequenceScalar(t, peer, "SELECT nextval('kept')", 30)
				_, description := enginetest.PreparedDescription(t, target, peer, "SELECT nextval('kept')")
				tempRef := description.Sequences.Constants[0].Ref
				temp := target.Catalog.State.Get(tempRef.Address)
				if _, err := target.ReplaceCatalog(ctx, source, before); err != nil {
					t.Fatal(err)
				}
				if target.Catalog.State.Get(tempRef.Address) != temp {
					t.Fatal("replacement changed retained TEMP descriptor")
				}
				enginetest.SessionSQL(t, peer, "UPDATE t SET a=0")
				var again bytes.Buffer
				if err := engine.Dump(ctx, target, &again); err != nil || !bytes.Equal(dump.Bytes(), again.Bytes()) {
					t.Fatal("row-dependent inquiry changed on replacement", err)
				}
				if err := engine.Restore(ctx, target, bytes.NewReader(dump.Bytes())); err != nil {
					t.Fatal(err)
				}
				enginetest.SessionSQL(t, peer, "INSERT INTO t VALUES(0)")
				enginetest.SequenceScalar(t, peer, "SELECT nextval('kept')", 31)
			})
		}
	}
}

func TestCheckReviewScalarInquiryStatementSnapshot(t *testing.T) {
	ctx := context.Background()
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	peer := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE anchor(a INT)")
	enginetest.SessionSQL(t, s, "COMMENT ON TABLE anchor IS 'old'")
	enginetest.SessionSQL(t, s, "CREATE TABLE t(a TEXT CONSTRAINT c CHECK(obj_description('anchor'::regclass,'pg_class') IS NOT DISTINCT FROM a))")
	view := e.CatalogRead()
	ref := enginetest.CatalogRef(t, e, view, "t")
	relation := view.MustRelation(ref.Address)
	inquiry := relation.Constraints.Check[0].Expression.(plan.DistinctExpr).Left
	op, err := s.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Finish(context.Canceled)
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		e.Mu.Unlock()
		t.Fatal(err)
	}
	scope.RoutineAuth = auth
	e.CaptureCheckCommentSnapshotLocked(scope, relation)
	catalog, roles := scope.Inquiry.CommentCatalog, core.InquiryCommentRoles(&scope.Inquiry)
	e.Mu.Unlock()
	enginetest.SessionSQL(t, peer, "COMMENT ON TABLE anchor IS 'new'")
	e.Mu.Lock()
	// A later query-source opening shares, rather than replaces, this pair.
	source, captureErr := e.CaptureQuerySourcesRelock(scope, nil, true)
	e.Mu.Unlock()
	if captureErr != nil {
		t.Fatal(captureErr)
	}
	defer source.Close()
	if scope.Inquiry.CommentCatalog != catalog || core.InquiryCommentRoles(&scope.Inquiry) != roles {
		t.Fatal("query opening replaced the statement comment snapshot")
	}
	query := exec.State{Source: source, Input: scope.Input, Output: scope.Output}
	evaluation := query.Evaluation(ctx)
	evaluation.RoutineRecipe = true
	evaluation.RoutineChecks = relation.Constraints.Check[0].Dependencies
	evaluation.RoutineConsumer = relation
	if err := exec.AdmitRoutineCall(&evaluation, inquiry, true, false); err != nil {
		t.Fatal(err)
	}
	value, err := inquiry.Eval(&evaluation)
	if err != nil {
		t.Fatal(err)
	}
	text, err := value.Text()
	if err != nil || text != "old" {
		t.Fatal("inquiry did not retain its immutable snapshot", text, err)
	}
}

func TestCheckReviewScalarNoInquirySnapshotDemand(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(a INT CONSTRAINT c CHECK(a=1))")
	view := e.CatalogRead()
	ref := enginetest.CatalogRef(t, e, view, "t")
	relation := view.MustRelation(ref.Address)
	scope := &core.StatementScope{}
	e.Mu.Lock()
	e.CaptureCheckCommentSnapshotLocked(scope, relation)
	e.Mu.Unlock()
	if scope.Inquiry.CommentCatalog.State() != nil || core.InquiryDeparseAuth(&scope.Inquiry).RoleRecord != nil {
		t.Fatal("unrelated CHECK captured comment metadata")
	}
}
