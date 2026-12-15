package enginetests_test

import (
	"reflect"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestTablesampleSeedBind(t *testing.T) {
	e := engine.New()
	for _, sql := range []string{
		"CREATE TABLE t(id integer NOT NULL, x float8)",
		"INSERT INTO t VALUES(1,7),(2,8),(3,9),(4,10)",
	} {
		enginetest.Run(t, e, sql)
	}
	findSample := func(root plan.Node) *plan.TableSample {
		var sample *plan.TableSample
		plan.VisitCTEQuery(root, func(node plan.Node) {
			if source, ok := node.(*plan.SourceNode); ok && source.Sample != nil {
				sample = source.Sample
			}
		}, func(expr.Expr) {}, true)
		return sample
	}
	bind := func(sql string) (*plan.TableSample, error) {
		t.Helper()
		raw := enginetest.Statement(t, sql).(*parser.Select)
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		e.Mu.Lock()
		defer e.Mu.Unlock()
		auth, err := e.AuthorizationLocked(op)
		if err != nil {
			return nil, err
		}
		binder := core.NewExpressionBinder(op.Context(), e, sqltype.InputEnvironment{}, op, nil)
		binder.Query.Auth = &auth
		query, err := binder.BindSelect(raw, false)
		if err != nil {
			return nil, err
		}
		return findSample(query.Root), nil
	}
	sample, err := bind("SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (7)")
	if err != nil {
		t.Fatal(err)
	}
	if sample == nil ||
		sample.Argument.ResultUsage().Type == nil || sample.Argument.ResultUsage().Type.ID() != sqltype.Float4 ||
		sample.Seed == nil || sample.Seed.ResultUsage().Type == nil || sample.Seed.ResultUsage().Type.ID() != sqltype.Float8 {
		t.Fatalf("literal seed did not bind as float8/real: %+v", sample)
	}
	tree := func(sample *plan.TableSample) string {
		root := &plan.ProjectNode{Child: &plan.SourceNode{Sample: sample}}
		var out strings.Builder
		if err := plan.AppendQueryTree(t.Context(), &out, root); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	other, err := bind("SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (8)")
	if err != nil {
		t.Fatal(err)
	}
	if tree(sample) == tree(other) {
		t.Fatal("distinct seeds share one analyzed identity")
	}
	visited := 0
	plan.QueryExpressions(&plan.SourceNode{Sample: sample}, func(bound expr.Expr) {
		if bound != nil {
			visited++
		}
	})
	if visited != 2 {
		t.Fatalf("sample walks visit %d expressions, want argument and seed", visited)
	}
	replacementValue, err := sqltype.Float(sample.Seed.ResultUsage().Type, 9)
	if err != nil {
		t.Fatal(err)
	}
	replacement := plan.LiteralExpr{Info: expr.Info{Usage: sample.Seed.ResultUsage()}, Value: replacementValue}
	rewrites := 0
	rewritten, err := plan.RewriteQueryExpressions(&plan.SourceNode{Sample: sample}, func(bound expr.Expr) (expr.Expr, bool, error) {
		if bound == sample.Seed {
			rewrites++
			return replacement, true, nil
		}
		return bound, false, nil
	})
	if err != nil || rewrites != 1 || !reflect.DeepEqual(rewritten.(*plan.SourceNode).Sample.Seed, replacement) || sample.Seed == replacement {
		t.Fatal("seed rewrite lost the source or mutated its backing", rewrites, rewritten, err)
	}
	nullSeed, err := bind("SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE (NULL)")
	if err != nil {
		t.Fatal(err)
	}
	if nullSeed.Seed == nil || nullSeed.Seed.ResultUsage().Type == nil || nullSeed.Seed.ResultUsage().Type.ID() != sqltype.Float8 {
		t.Fatalf("NULL seed did not bind as float8: %+v", nullSeed.Seed)
	}
	correlated, err := bind("SELECT id,(SELECT count(*) FROM t AS sampled TABLESAMPLE bernoulli(50) REPEATABLE (t.x)) AS n FROM t")
	if err != nil {
		t.Fatal(err)
	}
	if correlated == nil || correlated.Seed == nil || !correlated.Seed.Properties().RowDependent {
		t.Fatalf("correlated seed lost its ancestor reference: %+v", correlated)
	}
	columns := 0
	analyze.WalkQueryArgumentExpression(correlated.Seed, func(bound expr.Expr) {
		if column, ok := bound.(plan.ColumnExpr); ok {
			columns++
			if column.Scope != 1 || column.Slot != 1 || column.Origin.Address.ObjectID == 0 || column.Origin.Address.SubID != 2 {
				t.Fatalf("correlated seed lost its captured column identity: %+v", column)
			}
		}
	})
	if columns != 1 {
		t.Fatalf("correlated seed carries %d ancestor columns", columns)
	}
	if _, err := bind("SELECT id FROM t TABLESAMPLE bernoulli(50) REPEATABLE ('x'::text)"); err == nil {
		t.Fatal("text seed admitted")
	} else {
		enginetest.Diagnostic(t, err, sqlstate.Error{
			Code: "42804", Message: "argument of REPEATABLE must be type double precision, not type text",
			Position: "56",
		})
	}
	enginetest.Run(t, e, "CREATE EXTENSION tsm_system_rows")
	if _, err := bind("SELECT id FROM t TABLESAMPLE system_rows(1) REPEATABLE (7)"); err == nil {
		t.Fatal("system_rows admitted REPEATABLE")
	} else {
		enginetest.Diagnostic(t, err, sqlstate.Error{
			Code: "0A000", Message: "tablesample method system_rows does not support REPEATABLE",
			Position: "30",
		})
	}
}
