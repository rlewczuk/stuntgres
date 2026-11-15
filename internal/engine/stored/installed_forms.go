package stored

import (
	"context"
	"errors"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

// installedForm contains only immutable diagnostics and call shape shared by both renderers.
// Captured procedures and refs remain local to the wrapper being rendered.
type installedForm struct {
	invalidReference                  string
	deparseNamespace, storedNamespace string
	customCall                        bool
}

var installedForms = [...]installedForm{
	{invalidReference: "stuntgres: invalid stored amcheck reference", deparseNamespace: "stuntgres: missing amcheck namespace", storedNamespace: "stuntgres: missing amcheck namespace", customCall: true},                                                            // InstalledAmcheckExpr
	{invalidReference: "stuntgres: invalid stored autoinc reference", deparseNamespace: "stuntgres: missing autoinc namespace", storedNamespace: "stuntgres: missing autoinc namespace", customCall: false},                                                           // InstalledAutoincExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing connectby namespace", storedNamespace: "stuntgres: missing stored connectby namespace", customCall: false},                                                                                           // InstalledConnectbyExpr
	{invalidReference: "stuntgres: invalid stored crypto reference", deparseNamespace: "stuntgres: missing crypto function namespace", storedNamespace: "stuntgres: missing stored crypto namespace", customCall: false},                                              // InstalledCryptoExpr
	{invalidReference: "stuntgres: invalid stored cube reference", deparseNamespace: "stuntgres: missing cube function namespace", storedNamespace: "stuntgres: missing stored cube namespace", customCall: false},                                                    // InstalledCubeExpr
	{invalidReference: "stuntgres: invalid stored cube spatial reference", deparseNamespace: "stuntgres: missing cube spatial function namespace", storedNamespace: "stuntgres: missing stored cube spatial namespace", customCall: false},                            // InstalledCubeSpatialExpr
	{invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},                                                               // InstalledDblinkBuildSQLDeleteExpr
	{invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},                                                               // InstalledDblinkBuildSQLInsertExpr
	{invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},                                                               // InstalledDblinkBuildSQLUpdateExpr
	{invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},                                                               // InstalledDblinkConnectionExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing dblink_get_pkey namespace", storedNamespace: "stuntgres: missing dblink_get_pkey namespace", customCall: false},                                                                                      // InstalledDblinkGetPkeyExpr
	{invalidReference: "invalid stored earth reference", deparseNamespace: "missing earth function namespace", storedNamespace: "missing earth function namespace", customCall: false},                                                                                // InstalledEarthExpr
	{invalidReference: "stuntgres: invalid stored earth point reference", deparseNamespace: "stuntgres: missing earth point function namespace", storedNamespace: "stuntgres: missing stored earth point namespace", customCall: false},                               // InstalledEarthPointExpr
	{invalidReference: "stuntgres: invalid stored Levenshtein reference", deparseNamespace: "stuntgres: missing Levenshtein function namespace", storedNamespace: "stuntgres: missing stored Levenshtein namespace", customCall: false},                               // InstalledLevenshteinExpr
	{invalidReference: "stuntgres: invalid stored Metaphone reference", deparseNamespace: "stuntgres: missing Metaphone function namespace", storedNamespace: "stuntgres: missing stored Metaphone namespace", customCall: false},                                     // InstalledMetaphoneExpr
	{invalidReference: "stuntgres: invalid stored pageinspect reference", deparseNamespace: "stuntgres: missing pageinspect namespace", storedNamespace: "stuntgres: missing pageinspect namespace", customCall: true},                                                // InstalledPageinspectExpr
	{invalidReference: "stuntgres: invalid stored pg_buffercache aggregate reference", deparseNamespace: "stuntgres: missing pg_buffercache aggregate namespace", storedNamespace: "stuntgres: missing stored pg_buffercache aggregate namespace", customCall: false}, // InstalledPgBuffercacheAggregateExpr
	{invalidReference: "stuntgres: invalid stored pg_buffercache eviction reference", deparseNamespace: "stuntgres: missing pg_buffercache eviction namespace", storedNamespace: "stuntgres: missing stored pg_buffercache eviction namespace", customCall: false},    // InstalledPgBuffercacheEvictionExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing pg_buffercache namespace", storedNamespace: "stuntgres: missing stored pg_buffercache namespace", customCall: false},                                                                                 // InstalledPgBuffercacheExpr
	{invalidReference: "stuntgres: invalid stored pg_freespace reference", deparseNamespace: "stuntgres: missing pg_freespace namespace", storedNamespace: "stuntgres: missing pg_freespace namespace", customCall: true},                                             // InstalledPgFreespaceExpr
	{invalidReference: "stuntgres: invalid stored pg_prewarm reference", deparseNamespace: "stuntgres: missing pg_prewarm namespace", storedNamespace: "stuntgres: missing pg_prewarm namespace", customCall: true},                                                   // InstalledPgPrewarmExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing statement statistics namespace", storedNamespace: "stuntgres: missing stored statement statistics namespace", customCall: false},                                                                     // InstalledPgStatStatementsExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing statement statistics reset namespace", storedNamespace: "stuntgres: missing stored statement statistics reset namespace", customCall: true},                                                          // InstalledPgStatStatementsResetExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing pgp_armor_headers namespace", storedNamespace: "stuntgres: missing stored pgp_armor_headers namespace", customCall: false},                                                                           // InstalledPgpArmorHeadersExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing pgrowlocks namespace", storedNamespace: "stuntgres: missing stored pgrowlocks namespace", customCall: false},                                                                                         // InstalledPgrowlocksExpr
	{invalidReference: "stuntgres: invalid stored pgstattuple reference", deparseNamespace: "stuntgres: missing pgstattuple namespace", storedNamespace: "stuntgres: missing pgstattuple namespace", customCall: true},                                                // InstalledPgstattupleExpr
	{invalidReference: "stuntgres: invalid stored pgstatindex reference", deparseNamespace: "stuntgres: missing pgstatindex namespace", storedNamespace: "stuntgres: missing pgstatindex namespace", customCall: true},                                                // InstalledPgstattupleStatsExpr
	{invalidReference: "stuntgres: invalid stored pg_surgery reference", deparseNamespace: "stuntgres: missing pg_surgery namespace", storedNamespace: "stuntgres: missing pg_surgery namespace", customCall: true},                                                   // InstalledPgsurgeryExpr
	{invalidReference: "stuntgres: invalid stored pg_visibility reference", deparseNamespace: "stuntgres: missing pg_visibility namespace", storedNamespace: "stuntgres: missing pg_visibility namespace", customCall: true},                                          // InstalledPgvisibilityExpr
	{invalidReference: "stuntgres: invalid stored sslinfo reference", deparseNamespace: "stuntgres: missing sslinfo function namespace", storedNamespace: "stuntgres: missing stored sslinfo namespace", customCall: false},                                           // InstalledSSLInfoExpr
	{invalidReference: "stuntgres: invalid stored seg interval reference", deparseNamespace: "stuntgres: missing seg interval function namespace", storedNamespace: "stuntgres: missing stored seg interval namespace", customCall: false},                            // InstalledSegIntervalExpr
	{invalidReference: "stuntgres: invalid stored Soundex reference", deparseNamespace: "stuntgres: missing Soundex function namespace", storedNamespace: "stuntgres: missing stored Soundex namespace", customCall: false},                                           // InstalledSoundexExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing crosstab namespace", storedNamespace: "stuntgres: missing stored crosstab namespace", customCall: false},                                                                                             // InstalledTablefuncCrosstabExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing normal_rand namespace", storedNamespace: "stuntgres: missing stored normal_rand namespace", customCall: false},                                                                                       // InstalledTablefuncNormalExpr
	{invalidReference: "stuntgres: invalid stored uuid-ossp reference", deparseNamespace: "stuntgres: missing uuid-ossp function namespace", storedNamespace: "stuntgres: missing stored uuid-ossp namespace", customCall: false},                                     // InstalledUUIDOsspExpr
	{invalidReference: "", deparseNamespace: "stuntgres: missing verify_heapam namespace", storedNamespace: "stuntgres: missing stored verify_heapam namespace", customCall: false},                                                                                   // InstalledVerifyHeapamExpr
	{invalidReference: "", deparseNamespace: "missing xpath_table namespace", storedNamespace: "missing stored xpath_table namespace", customCall: false},                                                                                                             // InstalledXML2XPathTableExpr
}

// installedFormOf returns immutable diagnostics, never captured catalog authority.
func installedFormOf(node expr.Expr) *installedForm {
	switch node.(type) {
	case plan.InstalledAmcheckExpr:
		return &installedForms[0]
	case plan.InstalledAutoincExpr:
		return &installedForms[1]
	case plan.InstalledConnectbyExpr:
		return &installedForms[2]
	case plan.InstalledCryptoExpr:
		return &installedForms[3]
	case plan.InstalledCubeExpr:
		return &installedForms[4]
	case plan.InstalledCubeSpatialExpr:
		return &installedForms[5]
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		return &installedForms[6]
	case plan.InstalledDblinkBuildSQLInsertExpr:
		return &installedForms[7]
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		return &installedForms[8]
	case plan.InstalledDblinkConnectionExpr:
		return &installedForms[9]
	case plan.InstalledDblinkGetPkeyExpr:
		return &installedForms[10]
	case plan.InstalledEarthExpr:
		return &installedForms[11]
	case plan.InstalledEarthPointExpr:
		return &installedForms[12]
	case plan.InstalledLevenshteinExpr:
		return &installedForms[13]
	case plan.InstalledMetaphoneExpr:
		return &installedForms[14]
	case plan.InstalledPageinspectExpr:
		return &installedForms[15]
	case plan.InstalledPgBuffercacheAggregateExpr:
		return &installedForms[16]
	case plan.InstalledPgBuffercacheEvictionExpr:
		return &installedForms[17]
	case plan.InstalledPgBuffercacheExpr:
		return &installedForms[18]
	case plan.InstalledPgFreespaceExpr:
		return &installedForms[19]
	case plan.InstalledPgPrewarmExpr:
		return &installedForms[20]
	case plan.InstalledPgStatStatementsExpr:
		return &installedForms[21]
	case plan.InstalledPgStatStatementsResetExpr:
		return &installedForms[22]
	case plan.InstalledPgpArmorHeadersExpr:
		return &installedForms[23]
	case plan.InstalledPgrowlocksExpr:
		return &installedForms[24]
	case plan.InstalledPgstattupleExpr:
		return &installedForms[25]
	case plan.InstalledPgstattupleStatsExpr:
		return &installedForms[26]
	case plan.InstalledPgsurgeryExpr:
		return &installedForms[27]
	case plan.InstalledPgvisibilityExpr:
		return &installedForms[28]
	case plan.InstalledSSLInfoExpr:
		return &installedForms[29]
	case plan.InstalledSegIntervalExpr:
		return &installedForms[30]
	case plan.InstalledSoundexExpr:
		return &installedForms[31]
	case plan.InstalledTablefuncCrosstabExpr:
		return &installedForms[32]
	case plan.InstalledTablefuncNormalExpr:
		return &installedForms[33]
	case plan.InstalledUUIDOsspExpr:
		return &installedForms[34]
	case plan.InstalledVerifyHeapamExpr:
		return &installedForms[35]
	case plan.InstalledXML2XPathTableExpr:
		return &installedForms[36]
	}
	return nil
}

// installedSQL preserves each installed wrapper's original validation and rendering order.
func (r *Deparser) installedSQL(ctx context.Context, node expr.Expr, form *installedForm, child func(expr.Expr) (string, error), identifier func(string) string) (string, error) {
	function := func(name string, args []expr.Expr, implicit bool) (string, error) {
		// Both name components already passed through the caller's Identifier.
		// With quote-all enabled even empty or quote-containing names start
		// with a quote; the general renderer's whole-name fallback is unreachable.
		parts := make([]string, len(args))
		for i, arg := range args {
			argRenderer := *r
			argRenderer.ShowImplicit = implicit
			text, err := argRenderer.SQL(ctx, arg, DeparseParent{})
			if err != nil {
				return "", err
			}
			parts[i] = text
		}
		return name + "(" + strings.Join(parts, ", ") + ")", nil
	}
	switch n := node.(type) {
	case plan.InstalledAmcheckExpr:
		if err := ValidateInstalledAmcheck(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return amcheckCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledAutoincExpr:
		if err := ValidateInstalledAutoinc(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, nil, true)
	case plan.InstalledConnectbyExpr:
		if err := ValidateInstalledConnectby(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledCryptoExpr:
		if err := ValidateInstalledCrypto(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledCubeExpr:
		if err := ValidateInstalledCube(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledCubeSpatialExpr:
		procedure, err := currentCubeSpatialProcedure(n, r.Catalog)
		if err != nil {
			return "", err
		}
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args[:], true)
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		if err := ValidateInstalledDblinkBuildSQLDelete(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return dblinkDeleteCallSQL(n, name, child)
	case plan.InstalledDblinkBuildSQLInsertExpr:
		if err := ValidateInstalledDblinkBuildSQLInsert(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return dblinkInsertCallSQL(n, name, child)
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		if err := ValidateInstalledDblinkBuildSQLUpdate(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return dblinkUpdateCallSQL(n, name, child)
	case plan.InstalledDblinkConnectionExpr:
		if err := ValidateInstalledDblinkConnection(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return dblinkConnectionCallSQL(n, name, child)
	case plan.InstalledDblinkGetPkeyExpr:
		if err := ValidateInstalledDblinkGetPkey(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, []expr.Expr{n.Arg}, true)
	case plan.InstalledEarthExpr:
		if err := ValidateInstalledEarth(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledEarthPointExpr:
		procedure, err := currentEarthPointProcedure(n, r.Catalog)
		if err != nil {
			return "", err
		}
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args[:], true)
	case plan.InstalledLevenshteinExpr:
		if err := ValidateInstalledLevenshtein(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledMetaphoneExpr:
		if err := ValidateInstalledMetaphone(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledPageinspectExpr:
		if err := ValidateInstalledPageinspect(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pageinspectCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledPgBuffercacheAggregateExpr:
		if err := ValidateInstalledPgBuffercacheAggregate(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, nil, true)
	case plan.InstalledPgBuffercacheEvictionExpr:
		if err := ValidateInstalledPgBuffercacheEviction(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledPgBuffercacheExpr:
		if err := ValidateInstalledPgBuffercache(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, nil, true)
	case plan.InstalledPgFreespaceExpr:
		if err := ValidateInstalledPgFreespace(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pgFreespaceCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledPgPrewarmExpr:
		if err := ValidateInstalledPgPrewarm(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pgPrewarmCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledPgStatStatementsExpr:
		if err := ValidateInstalledPgStatStatements(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Children(), true)
	case plan.InstalledPgStatStatementsResetExpr:
		if err := ValidateInstalledPgStatStatementsReset(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pgStatStatementsResetCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledPgpArmorHeadersExpr:
		if err := ValidateInstalledPgpArmorHeaders(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, []expr.Expr{n.Arg}, true)
	case plan.InstalledPgrowlocksExpr:
		if err := ValidateInstalledPgrowlocks(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, []expr.Expr{n.Arg}, true)
	case plan.InstalledPgstattupleExpr:
		if err := ValidateInstalledPgstattuple(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pgstattupleCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledPgstattupleStatsExpr:
		if err := ValidateInstalledPgstattupleStats(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pgstattupleStatsCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledPgsurgeryExpr:
		if err := ValidateInstalledPgsurgery(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pgsurgeryCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledPgvisibilityExpr:
		if err := ValidateInstalledPgvisibility(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return pgvisibilityCallSQL(n, procedure, name, identifier, child)
	case plan.InstalledSSLInfoExpr:
		if err := ValidateInstalledSSLInfo(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Children(), true)
	case plan.InstalledSegIntervalExpr:
		procedure, err := currentSegIntervalProcedure(n, r.Catalog)
		if err != nil {
			return "", err
		}
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args[:], true)
	case plan.InstalledSoundexExpr:
		if err := ValidateInstalledSoundex(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledTablefuncCrosstabExpr:
		if err := ValidateInstalledTablefuncCrosstab(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledTablefuncNormalExpr:
		if err := ValidateInstalledTablefuncNormal(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args[:], true)
	case plan.InstalledUUIDOsspExpr:
		if err := ValidateInstalledUUIDOssp(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	case plan.InstalledVerifyHeapamExpr:
		if err := ValidateInstalledVerifyHeapam(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args[:], true)
	case plan.InstalledXML2XPathTableExpr:
		if err := ValidateInstalledXML2XPathTable(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Procedure.Address())
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Args, true)
	}
	return "", errors.New("stuntgres: missing installed wrapper rendering")
}

// installedSQL renders an installed wrapper as replayable SQL and records
// its ref only after its reference, validator and namespace checks succeed.
func (r *ScalarRenderer) installedSQL(ctx context.Context, view catalog.Read, node expr.Expr, form *installedForm, child func(expr.Expr) (string, error)) (string, error) {
	switch n := node.(type) {
	case plan.InstalledAmcheckExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledAmcheck(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return amcheckCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledAutoincExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledAutoinc(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, nil)
	case plan.InstalledConnectbyExpr:
		if err := ValidateInstalledConnectby(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledCryptoExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledCrypto(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledCubeExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledCube(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledCubeSpatialExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		procedure, err := currentCubeSpatialProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args[:])
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledDblinkBuildSQLDelete(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return dblinkDeleteCallSQL(n, name, child)
	case plan.InstalledDblinkBuildSQLInsertExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledDblinkBuildSQLInsert(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return dblinkInsertCallSQL(n, name, child)
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledDblinkBuildSQLUpdate(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return dblinkUpdateCallSQL(n, name, child)
	case plan.InstalledDblinkConnectionExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledDblinkConnection(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return dblinkConnectionCallSQL(n, name, child)
	case plan.InstalledDblinkGetPkeyExpr:
		if err := ValidateInstalledDblinkGetPkey(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, []expr.Expr{n.Arg})
	case plan.InstalledEarthExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledEarth(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledEarthPointExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		procedure, err := currentEarthPointProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args[:])
	case plan.InstalledLevenshteinExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledLevenshtein(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledMetaphoneExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledMetaphone(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledPageinspectExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPageinspect(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pageinspectCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledPgBuffercacheAggregateExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgBuffercacheAggregate(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, nil)
	case plan.InstalledPgBuffercacheEvictionExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgBuffercacheEviction(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledPgBuffercacheExpr:
		if err := ValidateInstalledPgBuffercache(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, nil)
	case plan.InstalledPgFreespaceExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgFreespace(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pgFreespaceCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledPgPrewarmExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgPrewarm(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pgPrewarmCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledPgStatStatementsExpr:
		if err := ValidateInstalledPgStatStatements(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Children())
	case plan.InstalledPgStatStatementsResetExpr:
		if err := ValidateInstalledPgStatStatementsReset(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pgStatStatementsResetCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledPgpArmorHeadersExpr:
		if err := ValidateInstalledPgpArmorHeaders(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, []expr.Expr{n.Arg})
	case plan.InstalledPgrowlocksExpr:
		if err := ValidateInstalledPgrowlocks(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, []expr.Expr{n.Arg})
	case plan.InstalledPgstattupleExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgstattuple(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pgstattupleCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledPgstattupleStatsExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgstattupleStats(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pgstattupleStatsCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledPgsurgeryExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgsurgery(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pgsurgeryCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledPgvisibilityExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledPgvisibility(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return pgvisibilityCallSQL(n, procedure, name, catalog.QuoteIdentifier, child)
	case plan.InstalledSSLInfoExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledSSLInfo(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Ref.Address)
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Children())
	case plan.InstalledSegIntervalExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		procedure, err := currentSegIntervalProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args[:])
	case plan.InstalledSoundexExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledSoundex(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledTablefuncCrosstabExpr:
		if err := ValidateInstalledTablefuncCrosstab(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledTablefuncNormalExpr:
		if err := ValidateInstalledTablefuncNormal(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args[:])
	case plan.InstalledUUIDOsspExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) || n.Ref.Address.SubID != 0 || !r.sameRoutineDescriptor(view, n.Ref.Address, n.Procedure) {
			return "", errors.New(form.invalidReference)
		}
		if err := ValidateInstalledUUIDOssp(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledVerifyHeapamExpr:
		if err := ValidateInstalledVerifyHeapam(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args[:])
	case plan.InstalledXML2XPathTableExpr:
		if err := ValidateInstalledXML2XPathTable(n, view); err != nil {
			return "", err
		}
		procedure, _ := view.Procedure(n.Procedure.Address())
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	}
	return "", errors.New("stuntgres: missing installed wrapper rendering")
}
