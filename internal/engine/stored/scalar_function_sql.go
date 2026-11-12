package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

// The common sql entry validates provenance and records dependencies once.
func (r ScalarRenderer) ScalarFunctionSQL(ctx context.Context, view catalog.Read, node expr.Expr) (string, error) {
	switch n := node.(type) {
	case plan.InstalledAutoincExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored autoinc reference")
		}
		if err := ValidateInstalledAutoinc(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing autoinc namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), nil)
	case plan.InstalledPgPrewarmExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pg_prewarm reference")
		}
		if err := ValidateInstalledPgPrewarm(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing pg_prewarm namespace")
		}
		r.record(n.Ref)
		return pgPrewarmCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledPgFreespaceExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pg_freespace reference")
		}
		if err := ValidateInstalledPgFreespace(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing pg_freespace namespace")
		}
		r.record(n.Ref)
		return pgFreespaceCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledPgvisibilityExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pg_visibility reference")
		}
		if err := ValidateInstalledPgvisibility(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing pg_visibility namespace")
		}
		r.record(n.Ref)
		return pgvisibilityCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledPgsurgeryExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pg_surgery reference")
		}
		if err := ValidateInstalledPgsurgery(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing pg_surgery namespace")
		}
		r.record(n.Ref)
		return pgsurgeryCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledDblinkConnectionExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored dblink reference")
		}
		if err := ValidateInstalledDblinkConnection(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing dblink namespace")
		}
		r.record(n.Ref)
		return dblinkConnectionCallSQL(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored dblink reference")
		}
		if err := ValidateInstalledDblinkBuildSQLDelete(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing dblink namespace")
		}
		r.record(n.Ref)
		return dblinkDeleteCallSQL(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledDblinkBuildSQLInsertExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored dblink reference")
		}
		if err := ValidateInstalledDblinkBuildSQLInsert(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing dblink namespace")
		}
		r.record(n.Ref)
		return dblinkInsertCallSQL(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored dblink reference")
		}
		if err := ValidateInstalledDblinkBuildSQLUpdate(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing dblink namespace")
		}
		r.record(n.Ref)
		return dblinkUpdateCallSQL(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledPgstattupleExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pgstattuple reference")
		}
		if err := ValidateInstalledPgstattuple(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing pgstattuple namespace")
		}
		r.record(n.Ref)
		return pgstattupleCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledPgstattupleStatsExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pgstatindex reference")
		}
		if err := ValidateInstalledPgstattupleStats(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing pgstatindex namespace")
		}
		r.record(n.Ref)
		return pgstattupleStatsCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledPageinspectExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pageinspect reference")
		}
		if err := ValidateInstalledPageinspect(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing pageinspect namespace")
		}
		r.record(n.Ref)
		return pageinspectCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledAmcheckExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored amcheck reference")
		}
		if err := ValidateInstalledAmcheck(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing amcheck namespace")
		}
		r.record(n.Ref)
		return amcheckCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.RangeConstructorExpr:
		if err := n.ValidateStoredProvider(); err != nil {
			return "", err
		}
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) {
			return "", fmt.Errorf("invalid stored constructor reference")
		}
		p, ok := r.descriptor(view, n.Ref.Address).(*catalog.Procedure)
		if !ok || !exec.SameRoutineDeclaration(p, n.Procedure) {
			return "", fmt.Errorf("invalid stored constructor declaration")
		}
		ns, ok := r.descriptor(view, p.Namespace()).(*catalog.Namespace)
		if !ok {
			return "", fmt.Errorf("missing constructor namespace")
		}
		r.record(n.Ref)
		return rangeConstructorCallSQL(n, catalog.QuoteIdentifier(ns.Name())+"."+catalog.QuoteIdentifier(p.Name()), func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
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
		} else if !ok || !exec.SameRoutineDeclaration(procedure, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored SQL routine declaration")
		}
		namespace, ok := r.descriptor(view, procedure.Namespace()).(*catalog.Namespace)
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored SQL routine namespace")
		}
		r.record(n.Ref)
		return routineCallSQL(n, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledEarthExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("invalid stored earth reference")
		}
		if err := ValidateInstalledEarth(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("missing earth function namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledCubeExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored cube reference")
		}
		if err := ValidateInstalledCube(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored cube namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledSoundexExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored Soundex reference")
		}
		if err := ValidateInstalledSoundex(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored Soundex namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledMetaphoneExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored Metaphone reference")
		}
		if err := ValidateInstalledMetaphone(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored Metaphone namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledLevenshteinExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored Levenshtein reference")
		}
		if err := ValidateInstalledLevenshtein(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored Levenshtein namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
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
	case plan.InstalledSSLInfoExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored sslinfo reference")
		}
		if err := ValidateInstalledSSLInfo(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored sslinfo namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Children())
	case plan.InstalledUUIDOsspExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored uuid-ossp reference")
		}
		if err := ValidateInstalledUUIDOssp(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored uuid-ossp namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledCryptoExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored crypto reference")
		}
		if err := ValidateInstalledCrypto(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored crypto namespace")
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
	case plan.InstalledEarthPointExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored earth point reference")
		}
		procedure, err := currentEarthPointProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored earth point namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args[:])
	case plan.InstalledCubeSpatialExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored cube spatial reference")
		}
		procedure, err := currentCubeSpatialProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored cube spatial namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args[:])
	case plan.InstalledSegIntervalExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored seg interval reference")
		}
		procedure, err := currentSegIntervalProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored seg interval namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args[:])
	case plan.InstalledTextExpr:
		if err := ValidateInstalledText(n, view); err != nil {
			return "", err
		}
		proc, ok := r.descriptor(view, n.Ref.Address).(*catalog.Procedure)
		if !ok || !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !analyze.ValidInstalledText(n) || !exec.SameRoutineDeclaration(proc, n.Procedure) {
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
	case plan.InstalledConnectbyExpr:
		if err := ValidateInstalledConnectby(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored connectby namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledTablefuncNormalExpr:
		if err := ValidateInstalledTablefuncNormal(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored normal_rand namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args[:])
	case plan.InstalledTablefuncCrosstabExpr:
		if err := ValidateInstalledTablefuncCrosstab(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored crosstab namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledPgBuffercacheEvictionExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pg_buffercache eviction reference")
		}
		if err := ValidateInstalledPgBuffercacheEviction(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored pg_buffercache eviction namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledXML2XPathTableExpr:
		if err := ValidateInstalledXML2XPathTable(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("missing stored xpath_table namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args)
	case plan.InstalledPgBuffercacheAggregateExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", fmt.Errorf("stuntgres: invalid stored pg_buffercache aggregate reference")
		}
		if err := ValidateInstalledPgBuffercacheAggregate(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored pg_buffercache aggregate namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), nil)
	case plan.InstalledPgBuffercacheExpr:
		if err := ValidateInstalledPgBuffercache(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored pg_buffercache namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), nil)
	case plan.InstalledDblinkGetPkeyExpr:
		if err := ValidateInstalledDblinkGetPkey(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing dblink_get_pkey namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), []expr.Expr{n.Arg})
	case plan.InstalledPgrowlocksExpr:
		if err := ValidateInstalledPgrowlocks(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored pgrowlocks namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), []expr.Expr{n.Arg})
	case plan.InstalledPgStatStatementsExpr:
		if err := ValidateInstalledPgStatStatements(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored statement statistics namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Children())
	case plan.InstalledPgStatStatementsResetExpr:
		if err := ValidateInstalledPgStatStatementsReset(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored statement statistics reset namespace")
		}
		r.record(n.Ref)
		return pgStatStatementsResetCallSQL(n, procedure, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), catalog.QuoteIdentifier, func(arg expr.Expr) (string, error) { return r.SQL(ctx, view, arg) })
	case plan.InstalledPgpArmorHeadersExpr:
		if err := ValidateInstalledPgpArmorHeaders(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored pgp_armor_headers namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), []expr.Expr{n.Arg})
	case plan.InstalledVerifyHeapamExpr:
		if err := ValidateInstalledVerifyHeapam(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", fmt.Errorf("stuntgres: missing stored verify_heapam namespace")
		}
		r.record(n.Ref)
		return r.functionSQL(ctx, view, catalog.QuoteIdentifier(namespace.Name())+"."+catalog.QuoteIdentifier(procedure.Name()), n.Args[:])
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
