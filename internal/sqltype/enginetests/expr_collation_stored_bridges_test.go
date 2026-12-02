package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Use the ordinary admitted statement/binding path, including its occurrence
// manifest and current attribute capabilities, rather than synthetic view roots.
func exprCollationStoredBinding(t *testing.T, e *core.Engine, owner *session.Session, q string) (analyze.Binding, *core.StatementScope) {
	t.Helper()
	op := enginetest.TransactionOperation(t, owner)
	t.Cleanup(op.Done)
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scope.Finish(nil) })
	ast := enginetest.Statement(t, q)
	if _, err := scope.Describe(ast); err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var bound analyze.Binding
	if err == nil {
		bound, err = core.Describe(op.Ctx, e.AnalysisHost(op), ast, auth, scope.LockedRef, scope.Input, nil, &scope.QueryLockAdmission)
		scope.RoutineAuth, scope.RoutineDependencies = auth, bound.Dependencies
	}
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return bound, scope
}

func TestExprCollationStoredPreflightDemand(t *testing.T) {
	e := engine.New()
	owner := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		`CREATE TABLE expr_preflight_t(id INT)`,
		`CREATE DOMAIN expr_preflight_c AS TEXT COLLATE "C"`,
		`CREATE DOMAIN expr_preflight_posix AS TEXT COLLATE "POSIX"`,
		`CREATE VIEW expr_preflight_v AS SELECT id,CAST(CASE WHEN ('A'::expr_preflight_c)=('A'::expr_preflight_posix) THEN TRUE ELSE FALSE END AS TEXT) AS unused,TRUE AS selected FROM expr_preflight_t ORDER BY id`,
	} {
		enginetest.SessionSQL(t, owner, q)
	}
	read := e.CatalogRead()
	ref := enginetest.CatalogRef(t, e, read, "expr_preflight_v")
	definition := stored.ViewOf(read.MustRelation(ref.Address))
	frozen := definition.Query().Root
	for _, tc := range []struct {
		name, q string
		uses    []int
		fail    bool
	}{
		{"unused", `SELECT id,selected FROM expr_preflight_v WHERE id=1`, []int{0, 2}, false},
		{"selected", `SELECT unused FROM expr_preflight_v WHERE id=1`, []int{1, 0}, true},
		{"full", `SELECT * FROM expr_preflight_v WHERE id=1`, []int{0, 1, 2}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, scope := exprCollationStoredBinding(t, e, owner, tc.q)
			if len(bound.QuerySources) != 1 || !reflect.DeepEqual(bound.QuerySources[0].Uses, tc.uses) {
				t.Fatal("ordinary source occurrence uses", bound.QuerySources, tc.uses)
			}
			evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background(), Host: core.HostOf(scope), Input: scope.Input, Output: scope.Output}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: bound.Query.Root.(*plan.ProjectNode).Frame}}
			err := view.ValidateQueryJoinExecution(&evaluation, bound.Query.Root, e.CatalogRead(), 0)
			if tc.fail {
				var diagnostic *sqlstate.Error
				want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42P22", Message: "could not determine which collation to use for string comparison", Hint: "Use the COLLATE clause to set the collation explicitly."}
				if !errors.As(err, &diagnostic) || *diagnostic != want {
					t.Fatal("demanded legality preflight lost provider error", err)
				}
			} else if err != nil {
				t.Fatal("legality preflight demanded unused stored payload", err)
			}
			if definition.Query().Root != frozen {
				t.Fatal("legality mutated frozen definition")
			}
		})
	}
}

func TestExprCollationNestedPayloadDemand(t *testing.T) {
	e := engine.New()
	owner := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		`CREATE TABLE expr_nested_t(id INT,a TEXT COLLATE "C",b TEXT COLLATE "POSIX")`,
		`CREATE VIEW expr_nested_inner AS SELECT id,a=b AS unused,a COLLATE "C"=b AS selected FROM expr_nested_t ORDER BY id`,
		`CREATE VIEW expr_nested_outer AS SELECT id,unused,selected FROM expr_nested_inner`,
		`CREATE VIEW expr_nested_repeat AS SELECT l.id,l.unused,r.selected FROM expr_nested_inner l JOIN expr_nested_inner r ON l.id=r.id`,
		`CREATE VIEW expr_nested_frames AS SELECT l.id,r.selected FROM (SELECT id FROM expr_nested_inner) l JOIN (SELECT id,selected FROM expr_nested_inner) r ON l.id=r.id`,
	} {
		enginetest.SessionSQL(t, owner, q)
	}
	view := e.CatalogRead()
	innerRef := enginetest.CatalogRef(t, e, view, "expr_nested_inner")
	inner := view.MustRelation(innerRef.Address)
	innerRoot := stored.ViewOf(inner).Query().Root
	for _, tc := range []struct {
		name, q string
		outer   string
		want    [][]bool
	}{
		{"selected", `SELECT id,selected FROM expr_nested_outer WHERE id=1`, "expr_nested_outer", [][]bool{{true, false, true}}},
		{"full", `SELECT * FROM expr_nested_outer WHERE id=1`, "expr_nested_outer", [][]bool{{true, true, true}}},
		{"repeated", `SELECT id,selected FROM expr_nested_repeat WHERE id=1`, "expr_nested_repeat", [][]bool{{true, false, false}, {true, false, true}}},
		{"frames", `SELECT id,selected FROM expr_nested_frames WHERE id=1`, "expr_nested_frames", [][]bool{{true, false, false}, {true, false, true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outerRef := enginetest.CatalogRef(t, e, view, tc.outer)
			outer := view.MustRelation(outerRef.Address)
			frozenRoot := stored.ViewOf(outer).Query().Root
			reads := make([][]int32, len(stored.ViewOf(outer).Sources()))
			for i, leaf := range stored.ViewOf(outer).Sources() {
				reads[i] = append([]int32(nil), leaf.Reads...)
			}
			if (tc.name == "selected" || tc.name == "full") && !reflect.DeepEqual(reads[0], inner.Attributes) {
				t.Fatal("fixture lacks full frozen nested-read manifest", reads, inner.Attributes)
			}
			bound, scope := exprCollationStoredBinding(t, e, owner, tc.q)
			e.Mu.Lock()
			source, err := e.CaptureQuerySourcesRelock(scope, bound.QuerySources, false)
			e.Mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			bundle := source.Nested.Inputs
			if bundle == nil {
				t.Fatal("ordinary outer view did not open nested source")
			}
			occurrences := bundle.Sources
			if occurrences == nil {
				occurrences = []*exec.Source{bundle}
			}
			if len(occurrences) != len(tc.want) {
				t.Fatal("nested occurrence count", len(occurrences), len(tc.want))
			}
			for i, child := range occurrences {
				project, ok := child.Nested.Root.(*plan.ProjectNode)
				if !ok {
					t.Fatal("missing demanded nested projection", i, child.Nested.Root)
				}
				if len(project.Expressions) != 3 {
					t.Fatal("nested output layout changed", project.Schema())
				}
				for slot, live := range tc.want[i] {
					_, dead := project.Expressions[slot].(plan.LiteralExpr)
					if dead == live {
						t.Fatal("nested executable occurrence demand", tc.name, i, slot, "dead", dead, "want live", live)
					}
				}
				if child.Authority != source.Authority {
					t.Fatal("nested authorization capture changed")
				}
			}
			if stored.ViewOf(outer).Query().Root != frozenRoot || stored.ViewOf(inner).Query().Root != innerRoot {
				t.Fatal("nested demand mutated frozen source roots")
			}
			for i, leaf := range stored.ViewOf(outer).Sources() {
				if !reflect.DeepEqual(leaf.Reads, reads[i]) {
					t.Fatal("executable pruning weakened frozen ACL/dependency reads", i, leaf.Reads, reads[i])
				}
			}
		})
	}
}

func TestExprCollationDomainDerivation(t *testing.T) {
	e := engine.New()
	owner := enginetest.StartSession(t, e, nil)
	for _, q := range []string{
		`CREATE TABLE expr_domain_t(a TEXT COLLATE "C",b TEXT COLLATE "POSIX")`,
		`CREATE DOMAIN expr_domain_c AS TEXT COLLATE "C"`,
		`CREATE DOMAIN expr_domain_default AS TEXT`,
	} {
		enginetest.SessionSQL(t, owner, q)
	}
	text, _ := e.CatalogRead().LookupType(sqltype.Text)
	for _, tc := range []struct {
		name, q                            string
		ref                                uint32
		conflict, top, childConflict, want bool
	}{
		{"implicit-conflict-reset", `SELECT (a||b)::expr_domain_c=a AS v FROM expr_domain_t`, 950, false, false, true, false},
		{"top-explicit", `SELECT ('A' COLLATE "POSIX")::expr_domain_c=b AS v FROM expr_domain_t`, 951, false, true, false, true},
		{"nested-explicit-reset", `SELECT (('A' COLLATE "POSIX")||'')::expr_domain_c=b AS v FROM expr_domain_t`, 100, true, false, false, false},
		{"default-explicit-bubble", `SELECT (('A' COLLATE "POSIX")||'')::expr_domain_default=b AS v FROM expr_domain_t`, 951, false, false, false, true},
		{"default-conflict-bubble", `SELECT (a||b)::expr_domain_default=a AS v FROM expr_domain_t`, 100, true, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bound, _ := exprCollationStoredBinding(t, e, owner, tc.q)
			comparison, ok := bound.Query.Root.(*plan.ProjectNode).Expressions[0].(plan.ComparisonExpr)
			if !ok {
				t.Fatal("missing real comparison")
			}
			ref, conflict := comparison.Predicate.InputCollation()
			if (!tc.conflict && ref.ID != tc.ref) || !ref.Valid() || conflict != tc.conflict || comparison.ResultUsage().Collation.ID != 0 {
				t.Fatal("consumer authority", ref, conflict, comparison.ResultUsage())
			}
			left := comparison.Left
			if tc.top && left.ExplicitCollation().Character != strings.Index(tc.q, "COLLATE")+1 {
				t.Fatal("top explicit diagnostic location lost", left.ExplicitCollation())
			}
			if tc.name == "nested-explicit-reset" || tc.name == "implicit-conflict-reset" {
				if left.ResultUsage().Collation.ID != 950 || left.CollationIndeterminate() || left.ExplicitCollation().Character != 0 {
					t.Fatal("nondefault domain did not supply implicit declaration", left.ResultUsage(), left.ExplicitCollation())
				}
			}
			if tc.childConflict {
				if !left.Properties().RowDependent || len(bound.QuerySources) != 1 || !reflect.DeepEqual(bound.QuerySources[0].Uses, []int{0, 1}) {
					t.Fatal("domain reset discarded child properties/dependencies", left.Properties(), bound.QuerySources)
				}
			}
			value, err := comparison.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}, EvalFrame: exec.EvalFrame{Scope: 1, Frame: bound.Query.Root.(*plan.ProjectNode).Frame, Row: []sqltype.Value{sqltype.String(text, "A"), sqltype.String(text, "A")}}})
			if tc.conflict {
				var diagnostic *sqlstate.Error
				if !errors.As(err, &diagnostic) || *diagnostic != (sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42P22", Message: "could not determine which collation to use for string comparison", Hint: "Use the COLLATE clause to set the collation explicitly."}) {
					t.Fatal("consumer did not demand domain-derived conflict", err)
				}
			} else {
				truth, failure := value.Boolean()
				if err != nil || failure != nil || truth != tc.want {
					t.Fatal("domain-derived comparison", value, err, failure)
				}
			}
		})
	}
	t.Run("stored-destination", func(t *testing.T) {
		enginetest.SessionSQL(t, owner, `CREATE TABLE expr_domain_storage(a TEXT COLLATE "C",b TEXT COLLATE "POSIX",v TEXT COLLATE "POSIX" DEFAULT (('A' COLLATE "POSIX")||'')::expr_domain_c,g TEXT COLLATE "POSIX" GENERATED ALWAYS AS ((a||b)::expr_domain_c) STORED)`)
		view := e.CatalogRead()
		ref := enginetest.CatalogRef(t, e, view, "expr_domain_storage")
		table := view.MustRelation(ref.Address)
		definition := table.ColumnMeta.Defaults[table.Attributes[2]].Expression
		generation := table.ColumnMeta.Generations[table.Attributes[3]]
		if definition.ResultUsage() != table.Columns[2].Usage || generation.Expression.ResultUsage() != table.Columns[3].Usage || generation.Planned.ResultUsage() != table.Columns[3].Usage {
			t.Fatal("storage lost exact immutable destination usage")
		}
		if !generation.Expression.Properties().RowDependent || !generation.Planned.Properties().RowDependent {
			t.Fatal("storage erased domain child row demand")
		}
		rendered, err := stored.DefaultSQL(context.Background(), view, definition)
		if err != nil || !strings.Contains(rendered, "expr_domain_c") || !strings.Contains(rendered, "POSIX") {
			t.Fatal("storage erased semantic domain/annotation definition", rendered, err)
		}
		enginetest.SessionSQL(t, owner, `INSERT INTO expr_domain_storage(a,b) VALUES('A','A')`)
	})
}
