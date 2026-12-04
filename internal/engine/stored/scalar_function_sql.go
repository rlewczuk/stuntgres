package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
)

// The common sql entry validates provenance and records dependencies once.
func (r ScalarRenderer) ScalarFunctionSQL(ctx context.Context, view catalog.Read, node expr.Expr) (string, error) {
	if form := installedFormOf(node); form != nil {
		if form.customCall {
			return r.installedSQL(ctx, view, node, form, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
		}
		return r.installedSQL(ctx, view, node, form, nil)
	}
	switch n := node.(type) {
	case plan.RangeConstructorExpr:
		if err := n.ValidateStoredProvider(); err != nil {
			return "", err
		}
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) {
			return "", fmt.Errorf("invalid stored constructor reference")
		}
		p, ok := r.descriptor(view, n.Ref.Address).(*catalog.Procedure)
		if !ok || !routine.SameRoutineDeclaration(p, n.Procedure) {
			return "", fmt.Errorf("invalid stored constructor declaration")
		}
		ns, ok := r.descriptor(view, p.Namespace()).(*catalog.Namespace)
		if !ok {
			return "", fmt.Errorf("missing constructor namespace")
		}
		r.record(n.Ref)
		return rangeConstructorCallSQL(
			n,
			catalog.QuoteIdentifier(ns.Name())+"."+catalog.QuoteIdentifier(p.Name()),
			func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) },
		)
	case plan.SQLRoutineExpr:
		if err := n.ValidateStoredProvider(); err != nil {
			return "", err
		}
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) {
			return "", fmt.Errorf("stuntgres: invalid stored SQL routine reference")
		}
		procedure, ok := r.descriptor(view, n.Ref.Address).(*catalog.Procedure)
		if r.indexMetadata {
			var err error
			procedure, err = r.indexMetadataRoutine(view, n)
			if err != nil {
				return "", err
			}
		} else if !ok || !routine.SameRoutineDeclaration(procedure, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored SQL routine declaration")
		}
		namespace, ok := r.descriptor(view, procedure.Namespace()).(*catalog.Namespace)
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored SQL routine namespace")
		}
		r.record(n.Ref)
		return routineCallSQL(
			n,
			catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()),
			catalog.QuoteIdentifier,
			func(i int, arg expr.Expr) (string, error) { return r.routineArgumentSQL(ctx, view, n, i, arg) },
		)
	case plan.InstalledXML2Expr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored xml2 reference")
		}
		if err := ValidateInstalledXML2(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		if procedure.DeclarationBody != nil {
			if err := r.recordStoredRoutineDescriptor(view, n.Kernel); err != nil {
				return "", err
			}
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored xml2 namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InsertUsernameExpr:
		p, ok := n.RoutineReference.(*catalog.Procedure)
		if !ok || !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, p) {
			return "", fmt.Errorf("stuntgres: invalid stored insert_username reference")
		}
		if err := ValidateInsertUsername(n, view); err != nil {
			return "", err
		}
		current := view.MustProcedure(p.Address())
		namespace := view.MustNamespace(current.Namespace())
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(current.Name()), nil)
	case plan.CitextComparisonExpr:
		original, ok := n.RoutineReference.(*catalog.Procedure)
		if !ok || !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, original) {
			return "", fmt.Errorf("stuntgres: invalid stored citext comparison reference")
		}
		procedure, err := currentCitextComparison(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored citext comparison namespace")
		}
		spec, err := citextComparisonRendering(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()))
		if err != nil {
			return "", err
		}
		r.record(n.Ref)
		return r.rendering(ctx, view, spec)
	case plan.CitextPatternExpr:
		original, ok := n.RoutineReference.(*catalog.Procedure)
		if !ok || !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, original) {
			return "", fmt.Errorf("stuntgres: invalid stored citext pattern reference")
		}
		procedure, err := currentCitextPattern(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored citext pattern namespace")
		}
		spec, err := citextPatternRendering(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()))
		if err != nil {
			return "", err
		}
		r.record(n.Ref)
		return r.rendering(ctx, view, spec)
	case plan.HstoreComparisonExpr:
		original, ok := n.RoutineReference.(*catalog.Procedure)
		if !ok || !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, original) {
			return "", fmt.Errorf("stuntgres: invalid stored hstore comparison reference")
		}
		procedure, err := currentHstoreComparison(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored hstore comparison namespace")
		}
		spec, err := hstoreComparisonRendering(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()))
		if err != nil {
			return "", err
		}
		r.record(n.Ref)
		return r.rendering(ctx, view, spec)
	case plan.CubeComparisonExpr:
		original, ok := n.RoutineReference.(*catalog.Procedure)
		if !ok || !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, original) {
			return "", fmt.Errorf("stuntgres: invalid stored cube comparison reference")
		}
		procedure, err := currentCubeComparison(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored cube comparison namespace")
		}
		spec, err := cubeComparisonRendering(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()))
		if err != nil {
			return "", err
		}
		r.record(n.Ref)
		return r.rendering(ctx, view, spec)
	case plan.GinEnumCompareExpr:
		original, ok := n.RoutineReference.(*catalog.Procedure)
		if !ok || !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, original) {
			return "", fmt.Errorf("stuntgres: invalid stored enum comparator reference")
		}
		procedure, err := currentGinEnumCompare(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored enum comparator namespace")
		}
		spec, err := ginEnumCompareRendering(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()))
		if err != nil {
			return "", err
		}
		r.record(n.Ref)
		return r.rendering(ctx, view, spec)
	case plan.InstalledTextExpr:
		if err := ValidateInstalledText(n, view); err != nil {
			return "", err
		}
		proc, ok := r.descriptor(view, n.Ref.Address).(*catalog.Procedure)
		if !ok ||
			!ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) ||
			n.Ref.Address.SubID != 0 ||
			!analyze.ValidInstalledText(n) ||
			!routine.SameRoutineDeclaration(proc, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored installed function")
		}
		proc, _ = view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(proc.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored function namespace")
		}
		r.record(n.Ref)
		var operands [2]expr.Expr
		args := operands[:1]
		args[0] = n.Arg
		if n.Dictionary != nil {
			args = operands[:]
			args[0], args[1] = n.Dictionary, n.Arg
		}
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(proc.Name()), args)
	case plan.ExtensionPathsExpr:
		if r.CommentSnapshot != nil {
			*r.CommentSnapshot = true
		}
		if err := n.Validate(); err != nil {
			return "", err
		}
		args := [1]expr.Expr{n.Arg}
		return r.functionSQL(ctx, view, "pg_catalog.pg_extension_update_paths", args[:])
	case expr.Renderable:
		// Function nodes describe their stored form; engine wrappers that embed
		// one keep their explicit cases above.
		spec, err := n.Render()
		if err != nil {
			return "", err
		}
		spec, err = currentRoutineRendering(view, node, spec)
		if err != nil {
			return "", err
		}
		// Closed DEFAULT arguments may read statement state without a row
		// owner. Reuse the admission closure; never promote a volatile or
		// unclosed producer, or mutate its original rendering contract.
		if spec.Replay.RelationOnly && r.Owner == nil && node.Properties().Volatility <= expr.Stable && analyze.ClosedPgcryptoDefault(node) {
			spec.Replay.RelationOnly = false
		}
		return r.rendering(ctx, view, spec)
	default:
		return "", fmt.Errorf("stuntgres: unsupported stored default node")
	}
}
