package viewcmds_test

import (
	"context"
	"fmt"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
)

// The SQL below constructs real analyzed templates and index providers. The
// invariant under test is the production export -> parse -> rule-analysis path,
// not public SQL results or a hand-built imitation of analyze.ConflictKey.
func TestRuleInferenceDumpReanalysis(t *testing.T) {
	for _, expression := range []bool{false, true} {
		for _, cte := range []bool{false, true} {
			t.Run(fmt.Sprintf("expression=%v/cte=%v", expression, cte), func(t *testing.T) {
				e := engine.New()
				s := enginetest.StartSession(t, e, nil)
				for _, q := range []string{"CREATE TABLE src(v TEXT)", "CREATE TABLE sink(v TEXT)", "CREATE TABLE log(v TEXT)", "CREATE TABLE input(v TEXT)"} {
					enginetest.SessionSQL(t, s, q)
				}
				key := "v"
				if expression {
					key = "(lower(v))"
				}
				decoration := ` COLLATE pg_catalog."C" pg_catalog.text_pattern_ops`
				// Column indexes are supported providers; an expression inference
				// key must retain its expression and fail to match either one.
				enginetest.SessionSQL(t, s, "CREATE UNIQUE INDEX matching ON sink(v"+decoration+")")
				enginetest.SessionSQL(t, s, "CREATE UNIQUE INDEX ordinary ON sink(v)")
				action := "INSERT INTO sink VALUES(NEW.v) ON CONFLICT(" + key + decoration + ") DO NOTHING"
				if cte {
					action = "WITH moved AS (INSERT INTO sink SELECT v FROM input ON CONFLICT(" + key + decoration + ") DO NOTHING RETURNING v) INSERT INTO log SELECT NEW.v FROM moved"
				}
				enginetest.SessionSQL(t, s, "CREATE RULE r AS ON INSERT TO src DO "+action)
				enginetest.SessionSQL(t, s, "ALTER TABLE sink RENAME COLUMN v TO key")
				view := e.CatalogRead()
				srcRef := enginetest.CatalogRef(t, e, view, "src")
				sinkRef := enginetest.CatalogRef(t, e, view, "sink")
				inputRef := enginetest.CatalogRef(t, e, view, "input")
				matchingRef := enginetest.CatalogRef(t, e, view, "matching")
				ordinaryRef := enginetest.CatalogRef(t, e, view, "ordinary")
				persisted := stored.RulesOf(view.MustRelation(srcRef.Address))[0]
				assertSourceOwnership := func(r stored.Rule) {
					t.Helper()
					if !cte {
						return
					}
					action := r.Actions()[0]
					body := action.Binding().CTEs[0]
					presentation := action.ModifierPresentations()[body.Statement]
					project := cteMutationOf(body).Query.Root.(*plan.ProjectNode)
					outer := action.Binding().Query.Root.(*plan.ProjectNode)
					if project.Frame == outer.Frame {
						t.Fatal("modifier and consumer share a SELECT capture frame")
					}
					source, ok := project.Expressions[0].(plan.ColumnExpr)
					if !ok || source.Scope == analyze.RulePseudoScope || source.Frame != project.Frame ||
						source.Origin.Address.ClassID != inputRef.Address.ClassID ||
						source.Origin.Address.ObjectID != inputRef.Address.ObjectID || source.Origin.Address.SubID != 1 {
						t.Fatal("modifier's analyzed projection no longer belongs to input.v")
					}
					path := analyze.ViewLiteralPath{Query: project.Frame, Clause: analyze.ViewTargetLiteral}
					column, ok := presentation.Columns()[path]
					if !ok || column.RuleSide != 0 || column.Frame != project.Frame {
						t.Fatal("modifier input column was replaced by the consumer's NEW recipe")
					}
					path.Query = outer.Frame
					if action.Presentation().Columns()[path].RuleSide != 2 {
						t.Fatal("consumer lost its independent NEW recipe")
					}
				}
				assertSourceOwnership(persisted)
				conflict := func(r stored.Rule) *analyze.InsertConflict {
					t.Helper()
					b := r.Actions()[0].Binding()
					if cte {
						if len(b.CTEs) != 1 || b.CTEs[0].Mutation == nil {
							t.Fatal("analyzed action lost its modifying CTE")
						}
						b = *cteMutationOf(b.CTEs[0])
					}
					if b.Insert.Conflict == nil || len(b.Insert.Conflict.Keys) != 1 {
						t.Fatal("analyzed modifier lost its inference key")
					}
					return b.Insert.Conflict
				}
				original := conflict(persisted)
				assertKey := func(c *analyze.InsertConflict, catalog catalog.Read) {
					t.Helper()
					k := c.Keys[0]
					if k.Collation != 950 || k.Class.Name != "text_pattern_ops" {
						t.Fatalf("retained decorations: collation=%d class=%q", k.Collation, k.Class.Name)
					}
					if expression {
						if k.Attribute != 0 || k.Expression == nil {
							t.Fatal("expression inference became attribute inference")
						}
					} else if k.Attribute != 1 || k.Expression != nil {
						t.Fatal("stable attribute inference changed")
					}
					parent := catalog.MustRelation(sinkRef.Address)
					for _, test := range []struct {
						ref  ids.ObjectRef
						want bool
					}{{matchingRef, !expression}, {ordinaryRef, false}} {
						index := catalog.MustRelation(test.ref.Address).SQLIndex
						got, err := dml.NewInsertConflictState(c, 0).Matches(parent, index)
						if err != nil || got != test.want {
							t.Fatalf("canonical inference match=%v want=%v error=%v", got, test.want, err)
						}
					}
				}
				assertKey(original, view)
				e.Mu.Lock()
				roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, view)
				e.Mu.Unlock()
				groups, err := stored.RuleDumpGroups(context.Background(), view, roles)
				if err != nil {
					t.Fatal(err)
				}
				if len(groups) != 1 {
					t.Fatalf("exported rule groups=%d want 1", len(groups))
				}
				parsed, err := parser.Parse(groups[0].SQL)
				if err != nil || len(parsed) != 1 {
					t.Fatalf("actual exported declaration cannot reparse: %v", err)
				}
				if _, ok := parsed[0].(*parser.CreateRule); !ok {
					t.Fatalf("exported declaration is %T", parsed[0])
				}
				// Reinstall the actual declaration through canonical rule analysis.
				enginetest.SessionSQL(t, s, "DROP RULE r ON src")
				op, err := s.Acquire(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				_, err = e.Execute(op, parsed[0], 0, nil)
				op.Done()
				if err != nil {
					t.Fatalf("exported rule reanalysis: %v\n%s", err, groups[0].SQL)
				}
				reboundView := e.CatalogRead()
				rebound := stored.RulesOf(reboundView.MustRelation(srcRef.Address))[0]
				assertSourceOwnership(rebound)
				assertKey(conflict(rebound), reboundView)
				assertKey(original, view)
			})
		}
	}
}

// cteMutationOf recovers a definition's binding for test assertions.
func cteMutationOf(definition *plan.CTEDefinition) *analyze.Binding {
	mutation, _ := analyze.MutationBinding(definition)
	return mutation
}
