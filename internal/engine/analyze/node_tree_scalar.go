package analyze

import (
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// capturesReleaseScalar reports a binding whose expressions become part of a
// stored definition. Leaf producers of every other binding capture nothing, and
// a node without captured operands captures nothing either.
func (b *Binder) capturesReleaseScalar() bool {
	c := &b.Consumer
	return b.capturesReleaseQuery() || b.Target.GeneratedOwner != nil || b.Target.RuleNamespace != nil ||
		c.DefaultConsumer || c.RoutineDefault || c.CheckConsumer || c.PolicyConsumer || c.PublicationConsumer ||
		c.IndexConsumer || c.IndexPredicateConsumer || c.StatisticsConsumer || c.PartitionConsumer != ""
}

// releaseArguments borrows only roots already captured by child analysis. It
// never executes, renders or binds an expression to supply missing metadata.
func releaseArguments(args ...expr.Expr) (*sqltype.NodeTreePayload, error) {
	roots := make([]*sqltype.NodeTreePayload, len(args))
	for i, arg := range args {
		roots[i] = plan.ExpressionNodeTree(arg)
		// Transient synthetic and unresolved parameter nodes are not
		// necessarily publishable producer expressions.
		if roots[i] == nil {
			return nil, nil
		}
	}
	return sqltype.NewNodeTreeList(roots...)
}

func releaseTypeFields(u sqltype.Usage) []sqltype.NodeTreeField {
	return []sqltype.NodeTreeField{sqltype.NodeTreeType(u.Type), sqltype.NodeTreeInt(int64(u.Typmod)), sqltype.NodeTreeUint(uint64(u.Collation.ID))}
}

func captureLogical(op uint8, args ...expr.Expr) (*sqltype.NodeTreePayload, error) {
	roots := make([]*sqltype.NodeTreePayload, len(args))
	for i, arg := range args {
		roots[i] = plan.ExpressionNodeTree(arg)
	}
	return releaseBoolean(op, roots...)
}

// captureSelectedOperator retains the operator belonging to the routine already
// selected by the real binder. This is exact catalog association lookup, not
// overload resolution or provider-name inference.
func (b *Binder) selectedOperatorForRoutine(procedure *catalog.Procedure, name string) (*catalog.Operator, error) {
	if procedure == nil {
		return nil, nil
	}
	if name == "!=" {
		name = "<>"
	}
	view := b.BindingCatalog()
	var selected *catalog.Operator
	for _, address := range view.State().OperatorNames().Buckets[catalog.OperatorNameKey{Namespace: procedure.Namespace(), Name: name}] {
		operator := view.MustOperator(address)
		if operator.Function != procedure.Address().ObjectID {
			continue
		}
		if selected != nil {
			return nil, fmt.Errorf("stuntgres: ambiguous selected operator metadata")
		}
		selected = operator
	}
	if selected != nil || procedure.Builtin != nil {
		return selected, nil
	}
	// An installed operator can have moved out of its routine's schema.
	for key, addresses := range view.State().OperatorNames().Buckets {
		if key.Name != name || key.Namespace == procedure.Namespace() {
			continue
		}
		for _, address := range addresses {
			operator := view.MustOperator(address)
			if operator.Function != procedure.Address().ObjectID {
				continue
			}
			if selected != nil {
				return nil, fmt.Errorf("stuntgres: ambiguous selected operator metadata")
			}
			selected = operator
		}
	}
	return selected, nil
}

// builtinOperator finds a builtin binary operator whose executable node carries
// no selected declaration. Its operands already have the declared input types.
func (b *Binder) builtinOperator(name string, args []expr.Expr) *catalog.Operator {
	if len(args) != 2 {
		return nil
	}
	view := b.BindingCatalog()
	namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}
	for _, address := range view.State().OperatorNames().Buckets[catalog.OperatorNameKey{Namespace: namespace, Name: name}] {
		operator := view.MustOperator(address)
		left, right := args[0].ResultUsage().Type, args[1].ResultUsage().Type
		if left != nil && right != nil && operator.Left == ids.OID(left.ID()) && operator.Right == ids.OID(right.ID()) {
			return operator
		}
	}
	return nil
}

func releaseInputCollation(info expr.Info) uint32 {
	if info.CollationConflict {
		return 0
	}
	return info.Usage.Collation.ID
}

func (b *Binder) captureSelectedOperator(kind sqltype.NodeTreeKind, info expr.Info, procedure *catalog.Procedure, name string, inputCollation uint32, args ...expr.Expr) (*sqltype.NodeTreePayload, error) {
	if !b.capturesReleaseScalar() {
		return nil, nil
	}
	selected, err := b.selectedOperatorForRoutine(procedure, name)
	if err != nil {
		return nil, err
	}
	list, err := b.releaseOperatorArguments(procedure, info, args)
	if err != nil {
		return nil, err
	}
	return releaseOperator(kind, info, selected, inputCollation, list)
}

// releaseOperatorArguments captures operands coerced to the selected routine's
// declared inputs.
func (b *Binder) releaseOperatorArguments(procedure *catalog.Procedure, info expr.Info, args []expr.Expr) (*sqltype.NodeTreePayload, error) {
	roots := make([]*sqltype.NodeTreePayload, len(args))
	var formals []string
	if procedure != nil {
		formals = strings.Split(string(procedure.Signature), ",")
	}
	for i, arg := range args {
		var formal *sqltype.Descriptor
		if len(formals) == len(args) {
			formal = b.releaseFormalType(formals[i], info.Usage.Type)
		}
		var err error
		if roots[i], err = b.releaseFormal(arg, formal); err != nil || roots[i] == nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeList(roots...)
}

func releaseOperator(kind sqltype.NodeTreeKind, info expr.Info, selected *catalog.Operator, inputCollation uint32, list *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	if selected == nil || list == nil {
		return nil, nil
	}
	return sqltype.NewNodeTreeNode(kind,
		sqltype.NodeTreeUint(uint64(selected.Address().ObjectID)), sqltype.NodeTreeUint(uint64(selected.Function)),
		sqltype.NodeTreeType(info.Usage.Type), sqltype.NodeTreeBool(false),
		sqltype.NodeTreeUint(uint64(info.Usage.Collation.ID)), sqltype.NodeTreeUint(uint64(inputCollation)),
		sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
}

func attachReleaseTree(node expr.Expr, root *sqltype.NodeTreePayload) (expr.Expr, error) {
	if root == nil {
		return node, nil
	}
	switch n := node.(type) {
	case plan.CoercionExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case plan.LiteralExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case plan.ArithmeticExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case plan.BitwiseExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case plan.ComparisonExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case plan.LikeExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case plan.InstalledTextExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case plan.InsertUsernameExpr:
		n.Info.ReleaseTree = root
		return n, nil
	case expr.Composite:
		info := expr.InfoOf(node)
		info.ReleaseTree = root
		return expr.Substitute(n, info, n.Children())
	default:
		return node, nil
	}
}

func (b *Binder) releaseArgumentCollation(args []expr.Expr) uint32 {
	var info expr.Info
	var err error
	for _, arg := range args {
		if arg == nil || arg.ResultUsage().Collation.ID == 0 {
			continue
		}
		if info.Usage.Type == nil {
			info.Usage = arg.ResultUsage()
		}
		info, err = CollatedInfo(b.BindingCatalog(), info, arg)
		if err != nil {
			return 0
		}
	}
	return releaseInputCollation(info)
}

func (b *Binder) captureOperatorResult(raw parser.OperatorExpr, node expr.Expr) (expr.Expr, error) {
	if node == nil || !b.capturesReleaseScalar() || plan.ExpressionNodeTree(node) != nil {
		return node, nil
	}
	procedure, err := routine.ExpressionRoutineDescriptor(node)
	if err != nil {
		return node, err
	}
	var storage [2]expr.Expr
	args := storage[:0]
	plan.ExpressionChildren(node, func(child expr.Expr) {
		if child != nil {
			args = append(args, child)
		}
	})
	name := raw.Name.Parts[len(raw.Name.Parts)-1].Text
	if procedure == nil {
		operator := b.builtinOperator(name, args)
		if operator == nil {
			return node, nil
		}
		list, err := releaseArguments(args...)
		if err != nil {
			return nil, err
		}
		root, err := releaseOperator(sqltype.NodeTreeOpExpr, expr.InfoOf(node), operator, b.releaseArgumentCollation(args), list)
		if err != nil {
			return nil, err
		}
		return attachReleaseTree(node, root)
	}
	if len(args) == 0 {
		return node, nil
	}
	root, err := b.captureSelectedOperator(sqltype.NodeTreeOpExpr, expr.InfoOf(node), procedure, name, b.releaseArgumentCollation(args), args...)
	if err != nil {
		return nil, err
	}
	return attachReleaseTree(node, root)
}

func (b *Binder) captureFunctionResult(raw parser.FunctionExpr, node expr.Expr) (expr.Expr, error) {
	if !b.capturesReleaseScalar() || plan.ExpressionNodeTree(node) != nil {
		return node, nil
	}
	procedure, err := routine.ExpressionRoutineDescriptor(node)
	if err != nil {
		return nil, err
	}
	// Field selection and aggregate/window dispatch retain their own node shape.
	if procedure == nil {
		return releaseFixedRoutine(node)
	}
	var storage [4]expr.Expr
	args := storage[:0]
	if composite, ok := node.(expr.Composite); ok {
		args = composite.Children()
	} else {
		plan.ExpressionChildren(node, func(child expr.Expr) {
			if child != nil {
				args = append(args, child)
			}
		})
		if len(args) == 0 && len(raw.Args) > 0 {
			return node, nil
		}
	}
	var inputCollation uint32
	variadic := raw.Variadic
	var list *sqltype.NodeTreePayload
	if routine, ok := node.(plan.SQLRoutineExpr); ok {
		list, variadic, err = b.releaseRoutineArguments(routine)
		// Input collation is assigned over the written arguments, before the
		// planner adds any default.
		inputCollation = b.releaseArgumentCollation(routine.Args[:routine.WrittenCount])
	} else {
		written := args
		_, declared := node.(functions.DatetimeMake)
		if len(raw.ArgNames) != 0 && len(raw.ArgNames) == len(raw.Args) && len(args) == strings.Count(string(procedure.Signature), ",")+1 && (declared || len(args) > len(raw.Args)) {
			// These executable operands follow the declared inputs.
			if written, err = b.releaseWrittenOrder(procedure, raw, args); err != nil {
				return nil, err
			}
		}
		if (raw.Syntax == parser.OrdinaryFunctionSyntax || raw.Syntax == parser.SimilarEscapeFunctionSyntax) &&
			raw.StringSyntax == parser.OrdinaryStringSyntax && len(raw.Args) < len(written) {
			written = written[:len(raw.Args)]
		}
		var packed bool
		list, inputCollation, packed, err = b.releaseWrittenArguments(procedure, raw, written, expr.InfoOf(node).Usage.Type)
		variadic = variadic || packed
	}
	if err != nil || list == nil {
		return node, err
	}
	info := expr.InfoOf(node)
	format := int64(0)
	if raw.Syntax != parser.OrdinaryFunctionSyntax && raw.Syntax != parser.SimilarEscapeFunctionSyntax || raw.StringSyntax != parser.OrdinaryStringSyntax {
		format = 3
	}
	result := releaseInputCollation(info)
	if result != 0 && inputCollation != 0 {
		// A collatable result takes the collation derived from the inputs.
		result = inputCollation
	}
	info.ReleaseTree, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeFuncExpr,
		sqltype.NodeTreeUint(uint64(procedure.Address().ObjectID)), sqltype.NodeTreeType(info.Usage.Type),
		sqltype.NodeTreeBool(expr.IsSetSource(node)), sqltype.NodeTreeBool(variadic), sqltype.NodeTreeInt(format),
		sqltype.NodeTreeUint(uint64(result)), sqltype.NodeTreeUint(uint64(inputCollation)),
		sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
	if err != nil {
		return nil, err
	}
	return attachReleaseTree(node, info.ReleaseTree)
}

// releaseFixedRoutine captures the released routines whose executable node is
// not associated with a catalog routine. Their operands already have the
// declared input types.
func releaseFixedRoutine(node expr.Expr) (expr.Expr, error) {
	var routine uint32
	switch n := node.(type) {
	case functions.NamespaceInquiry:
		routine = n.Kind.RoutineOID()
	case functions.UUIDExtract:
		routine = n.Kind.RoutineOID()
	default:
		return node, nil
	}
	var args []expr.Expr
	plan.ExpressionChildren(node, func(child expr.Expr) {
		if child != nil {
			args = append(args, child)
		}
	})
	list, err := releaseArguments(args...)
	if err != nil || list == nil {
		return node, err
	}
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeFuncExpr,
		sqltype.NodeTreeUint(uint64(routine)), sqltype.NodeTreeType(node.ResultUsage().Type),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(0),
		sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(0), sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
	if err != nil {
		return nil, err
	}
	return attachReleaseTree(node, root)
}

// releaseTextLiteral captures an unknown literal as the selected operator reads
// it: a TEXT Const, whatever concrete usage its executable occurrence retains.
func (b *Binder) releaseTextLiteral(node expr.Expr) (expr.Expr, error) {
	coercion, ok := node.(plan.CoercionExpr)
	if !ok {
		return node, nil
	}
	literal, ok := coercion.Child.(plan.LiteralExpr)
	if !ok {
		return node, nil
	}
	text := b.Type(sqltype.Text)
	value := sqltype.Null(text)
	if !literal.Value.IsNull() {
		raw, err := literal.Value.Text()
		if err != nil {
			return nil, err
		}
		value = sqltype.String(text, raw)
	}
	var err error
	coercion.Info.ReleaseTree, err = sqltype.NewNodeTreeConst(b.Ctx, text.Usage(), value)
	return coercion, err
}

func (b *Binder) releaseWrittenOrder(procedure *catalog.Procedure, raw parser.FunctionExpr, args []expr.Expr) ([]expr.Expr, error) {
	names, err := pgcatalog.ProcedureNameProjection(b.BindingCatalog(), procedure)
	if err != nil {
		return nil, err
	}
	written := make([]expr.Expr, len(raw.ArgNames))
	for i, label := range raw.ArgNames {
		written[i] = args[i]
		for slot := range args {
			if label.Text != "" && names.At(slot) == label.Text {
				written[i] = args[slot]
			}
		}
	}
	return written, nil
}

// releaseFormal captures an argument coerced to its declared input type.
// Polymorphic inputs are resolved by the caller, or retain the argument.
func (b *Binder) releaseFormal(arg expr.Expr, formal *sqltype.Descriptor) (*sqltype.NodeTreePayload, error) {
	root, source := plan.ExpressionNodeTree(arg), arg.ResultUsage()
	if root == nil || formal == nil || source.Type == nil || source.Type == formal || sqltype.IsPseudo(formal.ID()) || sqltype.IsPseudo(source.Type.ID()) {
		return root, nil
	}
	target := formal.Usage()
	if from := source.BaseUsage(); target.Collation.ID != 0 && from.Collation.ID != 0 {
		target.Collation = from.Collation
	}
	selected, err := sqltype.PlanCoercion(source, target, sqltype.Implicit)
	if err != nil {
		return root, nil
	}
	coerced, err := b.releaseNativeCast(root, source, target, selected, sqltype.Implicit)
	if err == nil && coerced == nil {
		return root, nil
	}
	return coerced, err
}

// releaseFormalType resolves one declared input type. The compatible family
// follows the resolved array result when the routine returns one.
func (b *Binder) releaseFormalType(token string, result *sqltype.Descriptor) *sqltype.Descriptor {
	id, err := strconv.ParseUint(token, 10, 32)
	if err != nil {
		return nil
	}
	if result != nil && result.IsArray() {
		switch id {
		case 5077:
			return result.Element()
		case 5078:
			return result
		}
	}
	typ, ok := b.BindingCatalog().LookupType(sqltype.ID(id))
	if !ok || sqltype.IsPseudo(typ.ID()) {
		return nil
	}
	return typ
}

// releaseWrittenArguments captures the analyzed argument list. A literal passed
// to an "any" formal is never resolved: it stays an uncollated UNKNOWN Const.
func (b *Binder) releaseWrittenArguments(
	procedure *catalog.Procedure,
	raw parser.FunctionExpr,
	written []expr.Expr,
	result *sqltype.Descriptor,
) (list *sqltype.NodeTreePayload, collation uint32, packed bool, err error) {
	variadic, err := pgcatalog.ProcedureVariadic(procedure)
	if err != nil {
		return nil, 0, false, err
	}
	var names pgcatalog.ProcedureNames
	labeled := len(raw.ArgNames) == len(written) && len(written) != 0
	if labeled {
		if names, err = pgcatalog.ProcedureNameProjection(b.BindingCatalog(), procedure); err != nil {
			return nil, 0, false, err
		}
	}
	formals := strings.Split(string(procedure.Signature), ",")
	roots := make([]*sqltype.NodeTreePayload, len(written))
	collated := make([]expr.Expr, 0, len(written))
	for i, arg := range written {
		slot := min(i, len(formals)-1)
		label := ""
		if labeled && raw.ArgNames[i].Text != "" {
			label = raw.ArgNames[i].Text
			for j := range formals {
				if names.At(j) == label {
					slot = j
				}
			}
		}
		packing := variadic != 0 && variadic != 2276 && !raw.Variadic && i >= len(formals)-1
		if formals[slot] == "2276" && i < len(raw.Args) {
			root, err := b.releaseUncontextualizedScalar(raw.Args[i], arg)
			if err != nil {
				return nil, 0, false, err
			}
			coercion, _ := arg.(plan.CoercionExpr)
			if root != plan.ExpressionNodeTree(arg) || coercion.UnknownInputCast != nil {
				roots[i] = root
				continue
			}
		}
		collated = append(collated, arg)
		formal := b.releaseFormalType(formals[slot], result)
		if packing && formal != nil {
			formal = formal.Element()
		}
		if roots[i], err = b.releaseFormal(arg, formal); err != nil || roots[i] == nil {
			return nil, 0, false, err
		}
		if label != "" {
			roots[i], err = sqltype.NewNodeTreeNode(sqltype.NodeTreeNamedArgExpr, sqltype.NodeTreeChild(roots[i]),
				sqltype.NodeTreeToken(label), sqltype.NodeTreeInt(int64(slot)), sqltype.NodeTreeLocation())
			if err != nil {
				return nil, 0, false, err
			}
		}
	}
	collation = b.releaseArgumentCollation(collated)
	if fixed := len(formals) - 1; variadic != 0 && variadic != 2276 && !raw.Variadic && len(written) > fixed {
		array := b.releaseFormalType(formals[fixed], nil)
		if array != nil && array.IsArray() && array.Element().ID() == sqltype.ID(variadic) {
			elements, err := sqltype.NewNodeTreeList(roots[fixed:]...)
			if err != nil {
				return nil, 0, false, err
			}
			tail := uint32(0)
			if array.Usage().Collation.ID != 0 {
				tail = b.releaseArgumentCollation(written[fixed:])
			}
			root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeArrayExpr, sqltype.NodeTreeType(array),
				sqltype.NodeTreeUint(uint64(tail)), sqltype.NodeTreeType(array.Element()), sqltype.NodeTreeChild(elements), sqltype.NodeTreeBool(false),
				sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation())
			if err != nil {
				return nil, 0, false, err
			}
			roots, packed = append(roots[:fixed:fixed], root), true
		}
	}
	list, err = sqltype.NewNodeTreeList(roots...)
	return list, collation, packed, err
}

func (b *Binder) releaseRoutineArguments(routine plan.SQLRoutineExpr) (*sqltype.NodeTreePayload, bool, error) {
	roots := make([]*sqltype.NodeTreePayload, 0, routine.WrittenCount)
	variadic := routine.Variadic
	for i := 0; i < routine.WrittenCount; {
		slot := routine.ChildSlots[i]
		source := routine.InputMap[slot]
		root := plan.ExpressionNodeTree(routine.Args[i])
		if root == nil {
			return nil, false, nil
		}
		if source.Expanded {
			tail := routine.Args[i : i+source.Count]
			usage, err := b.CollatedInfo(expr.Info{Usage: routine.Signature.Inputs[slot]}, tail...)
			if err != nil {
				return nil, false, err
			}
			root, err = releaseArray(usage.Usage, false, tail...)
			if err != nil || root == nil {
				return nil, false, err
			}
			variadic = true
		} else if len(routine.ArgNames) != 0 && routine.ArgNames[i].Text != "" {
			var err error
			root, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeNamedArgExpr, sqltype.NodeTreeChild(root),
				sqltype.NodeTreeToken(routine.ArgNames[i].Text), sqltype.NodeTreeInt(int64(slot)), sqltype.NodeTreeLocation())
			if err != nil {
				return nil, false, err
			}
		}
		roots = append(roots, root)
		i += source.Count
	}
	list, err := sqltype.NewNodeTreeList(roots...)
	return list, variadic, err
}

// Some consumers (e.g. NULL tests and XML attributes) do not ask PostgreSQL
// to resolve an UNKNOWN literal even when native execution transports it as text.
func (b *Binder) releaseUncontextualizedScalar(raw parser.Expr, node expr.Expr) (*sqltype.NodeTreePayload, error) {
	if unknownNullSyntax(raw) {
		return sqltype.NewNodeTreeUnknownConst(b.Ctx, b.Type(sqltype.Unknown), "", true)
	}
	for {
		// Casts among UNKNOWN and the polymorphic pseudo-types keep the literal.
		cast, ok := raw.(parser.CastExpr)
		if !ok || cast.TypeName.Name != "unknown" && cast.TypeName.Name != "anyelement" && cast.TypeName.Name != "anycompatible" && cast.TypeName.Name != "anynonarray" {
			break
		}
		raw = cast.Child
	}
	if literal, ok := raw.(parser.LiteralExpr); ok {
		switch literal.Value.Kind {
		case parser.NullValue:
			return sqltype.NewNodeTreeUnknownConst(b.Ctx, b.Type(sqltype.Unknown), "", true)
		case parser.StringValue:
			return sqltype.NewNodeTreeUnknownConst(b.Ctx, b.Type(sqltype.Unknown), literal.Value.Text, false)
		}
	}
	return plan.ExpressionNodeTree(node), nil
}

func (b *Binder) releaseRowConstructor(usage sqltype.Usage, mode sqltype.CoercionContext, fields []expr.Expr, raw []parser.Expr) (*sqltype.NodeTreePayload, error) {
	if !b.capturesReleaseScalar() {
		return nil, nil
	}
	typ := usage.Type.BaseType()
	roots := make([]*sqltype.NodeTreePayload, len(fields))
	format := releaseCastFormat(mode)
	var names *sqltype.NodeTreePayload
	if typ.ID() == 2249 {
		format = 2
		labels := make([]string, len(fields))
		for i := range fields {
			labels[i] = "f" + strconv.Itoa(i+1)
		}
		var err error
		names, err = releaseStrings(labels)
		if err != nil {
			return nil, err
		}
	}
	for i, field := range fields {
		var err error
		if typ.ID() == 2249 && i < len(raw) {
			roots[i], err = b.releaseUncontextualizedScalar(raw[i], field)
		} else {
			roots[i] = plan.ExpressionNodeTree(field)
		}
		if err != nil || roots[i] == nil {
			return nil, err
		}
	}
	list, err := sqltype.NewNodeTreeList(roots...)
	if err != nil {
		return nil, err
	}
	rowFormat := format
	if usage.Type.IsDomain() {
		rowFormat = 2
	}
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRowExpr, sqltype.NodeTreeChild(list),
		sqltype.NodeTreeType(typ), sqltype.NodeTreeInt(rowFormat), sqltype.NodeTreeChild(names), sqltype.NodeTreeLocation())
	if err != nil || !usage.Type.IsDomain() {
		return root, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeCoerceToDomain, sqltype.NodeTreeChild(root), sqltype.NodeTreeType(usage.Type),
		sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeInt(format), sqltype.NodeTreeLocation())
}
