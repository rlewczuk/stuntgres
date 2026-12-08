package analyze

import (
	"context"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

var releaseCastFacts = func() map[catalog.CastPair]sqltype.CastMetadata {
	m := make(map[catalog.CastPair]sqltype.CastMetadata, sqltype.CastMetadataCount())
	for i := range sqltype.CastMetadataCount() {
		fact, _ := sqltype.CastMetadataAt(i)
		m[catalog.CastPair{Source: fact.Source, Target: fact.Target}] = fact
	}
	return m
}()

func releaseCastFormat(mode sqltype.CoercionContext) int64 {
	if mode == sqltype.Explicit {
		return 1
	}
	return 2
}

func (b *Binder) releaseCoercion(info expr.Info, child expr.Expr, selected sqltype.CoercionPlan, mode sqltype.CoercionContext) (expr.Info, error) {
	root := plan.ExpressionNodeTree(child)
	if root == nil {
		return info, nil
	}
	var err error
	info.ReleaseTree, err = b.releaseNativeCast(root, child.ResultUsage(), info.Usage, selected, mode)
	return info, err
}

type releaseAuthority struct {
	Authority
	view catalog.Read
}

func (a releaseAuthority) ReadCatalog() catalog.Read { return a.view }

// ReleaseAssignment captures an assignment coercion that stored-definition code
// plans outside a live binder.
func ReleaseAssignment(ctx context.Context, view catalog.Read, info expr.Info, input expr.Expr, selected sqltype.CoercionPlan) (expr.Info, error) {
	b := &Binder{Ctx: ctx}
	b.Query.Auth = releaseAuthority{view: view}
	root := plan.ExpressionNodeTree(input)
	if root == nil {
		return info, nil
	}
	var err error
	info.ReleaseTree, err = b.releaseNativeCast(root, input.ResultUsage(), info.Usage, selected, sqltype.Assignment)
	return info, err
}

// ReleaseUncollatedAssignment is ReleaseAssignment for a producer that does not
// assign collations to the coercion nodes it adds.
func ReleaseUncollatedAssignment(ctx context.Context, view catalog.Read, info expr.Info, input expr.Expr, selected sqltype.CoercionPlan) (expr.Info, error) {
	root := plan.ExpressionNodeTree(input)
	if root == nil {
		return info, nil
	}
	b := &Binder{Ctx: ctx}
	b.Query.Auth = releaseAuthority{view: view}
	source, target := input.ResultUsage(), info.Usage
	if source.Type == target.Type && source.Typmod == target.Typmod {
		info.ReleaseTree = root
		return info, nil
	}
	source.Collation, target.Collation = sqltype.CollationRef{}, sqltype.CollationRef{}
	var err error
	info.ReleaseTree, err = b.releaseNativeCast(root, source, target, selected, sqltype.Assignment)
	return info, err
}

func (b *Binder) releaseNativeCast(child *sqltype.NodeTreePayload, source, target sqltype.Usage, selected sqltype.CoercionPlan, mode sqltype.CoercionContext) (*sqltype.NodeTreePayload, error) {
	return b.releaseNativeCastForm(child, source, target, selected, mode, releaseCastFormat(mode))
}

func (b *Binder) releaseNativeCastForm(child *sqltype.NodeTreePayload, source, target sqltype.Usage, selected sqltype.CoercionPlan, mode sqltype.CoercionContext, format int64) (*sqltype.NodeTreePayload, error) {
	if child == nil {
		return nil, nil
	}
	if source == target || mode == sqltype.Implicit && source.Type == target.Type && target.Typmod < 0 {
		// Implicit contexts coerce a type, never its modifier.
		return child, nil
	}
	if inner, collation, ok := child.CollateArgument(); ok {
		// Coercion applies below COLLATE, which survives only on a collatable type.
		source.Collation.ID = inner.ResultCollation()
		result := target
		if result.Collation.ID != 0 {
			result.Collation.ID = source.Collation.ID
		}
		root, err := b.releaseNativeCastForm(inner, source, result, selected, mode, format)
		if err != nil || root == nil || target.Collation.ID == 0 {
			return root, err
		}
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeCollateExpr, sqltype.NodeTreeChild(root), sqltype.NodeTreeUint(uint64(collation)), sqltype.NodeTreeLocation())
	}
	if target.Collation.ID != 0 {
		// A coercion exposes the collation derived from its input. A destination
		// column or domain never overrides it.
		if target.Collation = target.Type.Usage().Collation; source.Collation.ID != 0 {
			target.Collation = source.Collation
		}
		if source == target {
			return child, nil
		}
	}
	from, to := source.BaseUsage(), target.BaseUsage()
	if target.Type.IsDomain() && source.Type != target.Type {
		if from != to {
			base, err := sqltype.PlanCoercion(source, to, mode)
			if err != nil {
				return nil, err
			}
			child, err = b.releaseNativeCastForm(child, source, to, base, mode, 2)
			if err != nil || child == nil {
				return nil, err
			}
		}
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeCoerceToDomain, sqltype.NodeTreeChild(child),
			sqltype.NodeTreeType(target.Type), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(uint64(target.Collation.ID)),
			sqltype.NodeTreeInt(format), sqltype.NodeTreeLocation())
	}
	if source.Type.IsDomain() && !target.Type.IsDomain() {
		// Only a domain over the target type itself is relabeled. Every other
		// conversion reads the domain value directly.
		if from.Type == to.Type {
			relabel, inputForm := to, format
			relabel.Typmod = -1
			if to.Typmod >= 0 {
				inputForm = 2
			}
			var err error
			child, err = releaseDatumCast(child, relabel, inputForm, 'b')
			if err != nil || to.Typmod < 0 {
				return child, err
			}
			from = relabel
		}
		source = from
	}
	if from.Type.IsArray() && to.Type.IsArray() && (from.Type != to.Type || from.Typmod != to.Typmod) {
		pair := catalog.CastPair{Source: from.Type.ID(), Target: to.Type.ID()}
		if _, declared := releaseCastFacts[pair]; !declared {
			fromElement, toElement := from.Type.Element().Usage(), to.Type.Element().Usage()
			fromElement.Typmod, toElement.Typmod = from.Typmod, to.Typmod
			fromElement.Collation, toElement.Collation = from.Collation, to.Collation
			leaf, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeCaseTestExpr,
				sqltype.NodeTreeType(fromElement.Type), sqltype.NodeTreeInt(int64(fromElement.Typmod)), sqltype.NodeTreeUint(0))
			if err != nil {
				return nil, err
			}
			p, err := sqltype.PlanCoercion(fromElement, toElement, mode)
			if err != nil {
				return nil, err
			}
			element, err := b.releaseNativeCastForm(leaf, fromElement, toElement, p, mode, format)
			if err != nil || element == nil {
				return nil, err
			}
			return releaseArrayCast(child, element, target, format)
		}
	}
	if from.Type.ID() != to.Type.ID() {
		fact, present := releaseCastFacts[catalog.CastPair{Source: from.Type.ID(), Target: to.Type.ID()}]
		if present {
			inputForm := format
			if to.Typmod >= 0 {
				inputForm = 2
			}
			var err error
			if fact.Method == 'f' {
				result := to.Type.Usage()
				result.Collation = to.Collation
				if arity := b.releaseCastArity(fact.Function); arity > 1 {
					// The cast function itself consumes the modifier.
					args, e := b.releaseModifierArguments(child, int64(to.Typmod), mode, arity)
					if e != nil {
						return nil, e
					}
					return releaseCastFunction(fact.Function, target, from.Collation.ID, format, args...)
				}
				child, err = releaseCastFunction(fact.Function, result, from.Collation.ID, inputForm, child)
			} else {
				relabel := to
				relabel.Typmod = -1
				child, err = releaseDatumCast(child, relabel, inputForm, fact.Method)
			}
			if err != nil || to.Typmod < 0 {
				return child, err
			}
			from = to.Type.Usage()
			from.Collation = to.Collation
		} else if selected.FunctionExpression() {
			// An installed function-method cast is captured by declaredCoercion.
			// The native path must not substitute a provider or an I/O node for it.
			return nil, nil
		} else {
			if to.Typmod < 0 {
				return selected.CaptureNodeTreeCoercion(b.Ctx, child, nil, 0, target, format)
			}
			result := to
			result.Typmod = -1
			root, err := selected.CaptureNodeTreeCoercion(b.Ctx, child, nil, 0, result, 2)
			if err != nil || root == nil {
				return root, err
			}
			return b.releaseNativeCastForm(root, result, target, selected, mode, format)
		}
	}
	if fact, present := releaseCastFacts[catalog.CastPair{Source: to.Type.ID(), Target: to.Type.ID()}]; present && to.Typmod >= 0 && from.Typmod != to.Typmod {
		args, err := b.releaseModifierArguments(child, int64(to.Typmod), mode, b.releaseCastArity(fact.Function))
		if err != nil {
			return nil, err
		}
		return releaseCastFunction(fact.Function, target, from.Collation.ID, format, args...)
	}
	if from.Type == to.Type && source.Type == target.Type && from.Typmod == to.Typmod && from.Collation.ID == to.Collation.ID {
		return child, nil
	}
	return releaseDatumCast(child, target, format, 'b')
}

func (b *Binder) releaseCastArity(function uint32) int {
	procedure, ok := b.BindingCatalog().Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(function)})
	if !ok {
		return 1
	}
	return strings.Count(string(procedure.Signature), ",") + 1
}

// releaseModifierArguments supplies a cast function's value, type modifier and,
// when it takes one, the explicit-cast flag.
func (b *Binder) releaseModifierArguments(child *sqltype.NodeTreePayload, typmod int64, mode sqltype.CoercionContext, arity int) ([]*sqltype.NodeTreePayload, error) {
	modifier, err := b.releaseInteger(sqltype.Int4, typmod)
	if err != nil {
		return nil, err
	}
	args := []*sqltype.NodeTreePayload{child, modifier}
	if arity > 2 {
		typ := b.Type(sqltype.Bool)
		explicit, err := sqltype.NewNodeTreeConst(b.Ctx, typ.Usage(), sqltype.Boolean(typ, mode == sqltype.Explicit))
		if err != nil {
			return nil, err
		}
		args = append(args, explicit)
	}
	return args, nil
}

func releaseDatumCast(child *sqltype.NodeTreePayload, target sqltype.Usage, format int64, method byte) (*sqltype.NodeTreePayload, error) {
	if child == nil {
		return nil, nil
	}
	if method == 'i' {
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeCoerceViaIO, sqltype.NodeTreeChild(child), sqltype.NodeTreeType(target.Type),
			sqltype.NodeTreeUint(uint64(target.Collation.ID)), sqltype.NodeTreeInt(format), sqltype.NodeTreeLocation())
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeRelabelType, sqltype.NodeTreeChild(child), sqltype.NodeTreeType(target.Type),
		sqltype.NodeTreeInt(int64(target.Typmod)), sqltype.NodeTreeUint(uint64(target.Collation.ID)), sqltype.NodeTreeInt(format), sqltype.NodeTreeLocation())
}

func releaseArrayCast(child, element *sqltype.NodeTreePayload, target sqltype.Usage, format int64) (*sqltype.NodeTreePayload, error) {
	if child == nil || element == nil {
		return nil, nil
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeArrayCoerceExpr, sqltype.NodeTreeChild(child), sqltype.NodeTreeChild(element),
		sqltype.NodeTreeType(target.Type), sqltype.NodeTreeInt(int64(target.Typmod)), sqltype.NodeTreeUint(uint64(target.Collation.ID)),
		sqltype.NodeTreeInt(format), sqltype.NodeTreeLocation())
}

func releaseCastFunction(oid uint32, target sqltype.Usage, inputCollation uint32, format int64, args ...*sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	list, err := sqltype.NewNodeTreeList(args...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeFuncExpr, sqltype.NodeTreeUint(uint64(oid)), sqltype.NodeTreeType(target.Type),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(format), sqltype.NodeTreeUint(uint64(target.Collation.ID)),
		sqltype.NodeTreeUint(uint64(inputCollation)), sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseDeclaredCast(p *catalog.Procedure, child expr.Expr, target, first sqltype.Usage, mode sqltype.CoercionContext) (*sqltype.NodeTreePayload, error) {
	return b.releaseSelectedCast(p, child, target, first, mode, releaseCastFormat(mode))
}

func (b *Binder) releaseSelectedCast(p *catalog.Procedure, child expr.Expr, target, first sqltype.Usage, mode sqltype.CoercionContext, format int64) (*sqltype.NodeTreePayload, error) {
	root := plan.ExpressionNodeTree(child)
	if root == nil {
		return nil, nil
	}
	if child.ResultUsage().Type != first.Type {
		var err error
		root, err = releaseDatumCast(root, first, 2, 'b')
		if err != nil {
			return nil, err
		}
	}
	args := []*sqltype.NodeTreePayload{root}
	arity := 1 + strings.Count(string(p.Signature), ",")
	if arity > 1 {
		mod, err := b.releaseInteger(sqltype.Int4, int64(target.Typmod))
		if err != nil {
			return nil, err
		}
		args = append(args, mod)
	}
	if arity > 2 {
		typ := b.Type(sqltype.Bool)
		explicit, err := sqltype.NewNodeTreeConst(b.Ctx, typ.Usage(), sqltype.Boolean(typ, mode == sqltype.Explicit))
		if err != nil {
			return nil, err
		}
		args = append(args, explicit)
	}
	result := target
	if ids.OID(target.Type.ID()) != p.Result {
		typ, ok := b.definitionType(sqltype.ID(p.Result))
		if !ok {
			return nil, nil
		}
		result = typ.Usage()
	}
	function, err := releaseCastFunction(uint32(p.Address().ObjectID), result, child.ResultUsage().Collation.ID, format, args...)
	if err != nil || result == target {
		return function, err
	}
	return releaseDatumCast(function, target, format, 'b')
}

func (b *Binder) CaptureReleaseCoercion(child expr.Expr, target sqltype.Usage, mode sqltype.CoercionContext, format int64) (*sqltype.NodeTreePayload, error) {
	root := plan.ExpressionNodeTree(child)
	if root == nil || child.ResultUsage() == target {
		return root, nil
	}
	source := child.ResultUsage()
	selected, err := catalog.SelectCoercion(b.BindingCatalog(), source, target, mode)
	if err != nil {
		return nil, nil
	}
	if selected != nil {
		if selected.Method != "f" {
			return releaseDatumCast(root, target, format, selected.Method[0])
		}
		view := b.BindingCatalog()
		procedure, ok := view.Procedure(selected.Function)
		if !ok {
			return nil, nil
		}
		id, err := strconv.ParseUint(strings.SplitN(string(procedure.Signature), ",", 2)[0], 10, 32)
		if err != nil {
			return nil, err
		}
		first, ok := view.LookupType(sqltype.ID(id))
		if !ok {
			return nil, nil
		}
		return b.releaseSelectedCast(procedure, child, target, first.Usage(), mode, format)
	}
	// This special call only produces metadata, so a native plan is consulted
	// for its kind, not applied to any value.
	p, err := sqltype.PlanCoercion(source, target, mode)
	if err != nil {
		return nil, nil
	}
	return b.releaseNativeCastForm(root, source, target, p, mode, format)
}
