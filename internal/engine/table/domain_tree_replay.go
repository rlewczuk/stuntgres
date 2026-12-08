package table

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

func replayTreeRoles(ctx context.Context) authorization.Read {
	if roles, ok := regobj.RoleContextFormatter(ctx).(regobj.RoleOutput); ok {
		return roles.Roles
	}
	return authorization.Read{}
}

func captureDomainReplayTree(ctx context.Context, read catalog.Read, u sqltype.Usage, value sqltype.Value) (*typedef.DomainReplayTree, error) {
	actual, ok := read.LookupType(sqltype.PgNodeTree)
	if !ok || actual != u.Type || value.Type() != actual {
		return nil, fmt.Errorf("stuntgres: invalid native tree descriptor")
	}
	carrier, err := value.Tree()
	if err != nil {
		return nil, err
	}
	root := value.ExactNodeTree()
	owner, display, ok := typedef.ReplayedDomainTreePresentation(carrier)
	var presentation *typedef.DomainReplayPresentation
	if !ok {
		owner, presentation, err = captureTreePresentation(ctx, read, carrier, root)
		if err != nil {
			return nil, err
		}
	} else if display.Contextual != nil {
		owner, presentation, err = captureTreePresentation(ctx, read, display.Contextual, root)
		if err != nil {
			return nil, err
		}
	} else if display.Present {
		presentation = &typedef.DomainReplayPresentation{Plain: &display.Plain, Pretty: &display.Pretty, HasVars: display.HasVars, Multiple: display.Multiple}
	}
	key, err := actual.Output(ctx, value)
	if err != nil {
		return nil, err
	}
	return typedef.CaptureDomainReplayTreeRecipe(ctx, read, replayTreeRoles(ctx), root, owner, key, presentation, func(ctx context.Context, u sqltype.Usage, datum sqltype.Value) (typedef.DomainReplayNode, error) {
		return captureDomainReplayNode(ctx, read, u, datum, false)
	})
}

func captureTreePresentation(ctx context.Context, read catalog.Read, carrier sqltype.StructuralTree, root *sqltype.NodeTreePayload) (string, *typedef.DomainReplayPresentation, error) {
	output := sqltype.OutputEnvironment{ACLItem: regobj.ACLItemContextFormatter(ctx), Regrole: regobj.RoleContextFormatter(ctx)}
	r := stored.Deparser{Catalog: read, Output: output}
	columnSlot := func(column plan.ColumnExpr) (string, error) {
		return "\x00" + strconv.FormatInt(int64(column.Origin.Address.SubID), 10) + "\x00", nil
	}
	capture := func(owner string, vars, multiple bool, render func(stored.Deparser) (string, error)) (string, *typedef.DomainReplayPresentation, error) {
		if multiple {
			// Both valid request forms fail preflight; there is no SQL result.
			empty := ""
			return owner, &typedef.DomainReplayPresentation{Plain: &empty, Pretty: &empty, HasVars: vars, Multiple: true}, nil
		}
		plain, err := render(r)
		if err != nil {
			return "", nil, err
		}
		r.Pretty = true
		pretty, err := render(r)
		if err != nil {
			return "", nil, err
		}
		return owner, &typedef.DomainReplayPresentation{Plain: &plain, Pretty: &pretty, HasVars: vars}, nil
	}
	switch tree := carrier.(type) {
	case plan.BoundTree:
		if _, _, literal := root.ConstDatum(); literal {
			return typedef.ReplayTreeScalar, nil, nil
		}
		vars := tree.Expression.Properties().RowDependent
		if vars {
			r.ColumnSQL = columnSlot
		}
		return capture(typedef.ReplayTreeScalar, vars, false, func(r stored.Deparser) (string, error) {
			return r.SQL(ctx, tree.Expression, stored.DeparseParent{})
		})
	case plan.ExpressionListTree:
		return capture(typedef.ReplayTreeList, false, false, func(r stored.Deparser) (string, error) {
			r.RoutineDeclaration = true
			var out strings.Builder
			for i := range tree.Len() {
				if i != 0 {
					out.WriteString(", ")
				}
				part, err := r.SQL(ctx, tree.At(i), stored.DeparseParent{})
				if err != nil {
					return "", err
				}
				out.WriteString(part)
			}
			return out.String(), nil
		})
	case stored.PolicyCarrier:
		source, err := stored.PolicySQL(ctx, read, tree.Policy)
		if err != nil {
			return "", nil, err
		}
		predicate, err := stored.ReplayPredicateRecord(read, tree.ReplayRelation(), "", source)
		return typedef.ReplayTreePolicy, &typedef.DomainReplayPresentation{Predicate: predicate}, err
	case stored.TriggerCarrier:
		vars, multiple := replayHasVariables(tree.Preflight(ctx, 0)), replayHasVariables(tree.Preflight(ctx, 1))
		if vars && !multiple {
			r.Relation, _ = read.Relation(tree.ReplayRelation())
			r.ColumnSQL = columnSlot
		}
		return capture(typedef.ReplayTreeTrigger, vars, multiple, func(r stored.Deparser) (string, error) {
			return stored.TriggerDisplay(ctx, tree, r)
		})
	case stored.RewriteQualCarrier:
		event, source, err := tree.ReplayRecipe(ctx, read)
		if err != nil {
			return "", nil, err
		}
		if source == "" {
			return typedef.ReplayTreeRewriteQual, nil, nil
		}
		predicate, err := stored.ReplayPredicateRecord(read, tree.ReplayRelation(), event, source)
		return typedef.ReplayTreeRewriteQual, &typedef.DomainReplayPresentation{Predicate: predicate}, err
	case stored.RewriteActionCarrier:
		return typedef.ReplayTreeActions, nil, nil
	case *stored.RoutineProgram:
		return typedef.ReplayTreeProgram, nil, nil
	}
	if _, ok := proc.RoutineDeclarationRecipe(carrier); ok {
		return typedef.ReplayTreeDeclaration, nil, nil
	}
	if pgcatalog.IsBuiltinRewriteAction(carrier) {
		return typedef.ReplayTreeActions, nil, nil
	}
	if pgcatalog.IsBuiltinRewriteQual(carrier) {
		return typedef.ReplayTreeRewriteQual, nil, nil
	}
	if pgcatalog.IsPartitionBoundTree(carrier) {
		return typedef.ReplayTreePartition, nil, nil
	}
	if pgcatalog.IsTypeDefaultTree(carrier) {
		return typedef.ReplayTreeTypeDefault, nil, nil
	}
	return "", nil, fmt.Errorf("stuntgres: invalid native node tree replay owner")
}

func replayHasVariables(err error) bool {
	state, ok := err.(interface{ SQLState() string })
	return ok && state.SQLState() == "22023"
}

func walkDatumTreeReplayReferences(ctx context.Context, read catalog.Read, v sqltype.Value, add func(ids.ObjectAddress) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.IsNull() || v.Type() == nil {
		return nil
	}
	if v.Type().IsDomain() {
		base, err := v.BaseValue()
		if err != nil {
			return err
		}
		return walkDatumTreeReplayReferences(ctx, read, base, add)
	}
	if v.Type().ID() == sqltype.PgNodeTree {
		root := v.ExactNodeTree()
		if root == nil {
			return fmt.Errorf("stuntgres: invalid native node tree replay authority")
		}
		tree, err := v.Tree()
		if err != nil {
			return err
		}
		if _, display, replayed := typedef.ReplayedDomainTreePresentation(tree); replayed && display.Contextual != nil {
			tree = display.Contextual
		}
		switch t := tree.(type) {
		case stored.PolicyCarrier:
			if err := add(t.ReplayRelation()); err != nil {
				return err
			}
		case stored.RewriteQualCarrier:
			if root.RecipeKind() != sqltype.NodeTreeRecipeAbsent {
				if err := add(t.ReplayRelation()); err != nil {
					return err
				}
			}
		}
		scalar := func(root *sqltype.NodeTreePayload, _ sqltype.Usage, value sqltype.Value) error {
			leaf := -1
			return catalog.VisitAliasLeaves(value, func(address ids.ObjectAddress) error {
				leaf++
				if address.ObjectID == 0 || root.UnownedAlias(leaf) {
					return nil
				}
				if _, ok := read.Descriptor(address); !ok {
					return nil
				}
				return add(address)
			})
		}
		return typedef.WalkDomainReplayTreeReferences(ctx, read, replayTreeRoles(ctx), root, add, scalar)
	}
	for i := range v.ArrayLen() {
		if err := walkDatumTreeReplayReferences(ctx, read, v.ArrayElement(i), add); err != nil {
			return err
		}
	}
	for i := range v.CompositeLen() {
		if err := walkDatumTreeReplayReferences(ctx, read, v.CompositeField(i), add); err != nil {
			return err
		}
	}
	return nil
}
