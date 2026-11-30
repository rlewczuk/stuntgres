package stored

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
)

// installedForm contains only immutable diagnostics and call shape shared by both renderers.
// Captured procedures and refs remain local to the wrapper being rendered.
type installedForm struct {
	invalidReference                  string
	deparseNamespace, storedNamespace string
	customCall                        bool
}

// installedForms has one row per installed wrapper type that the renderers
// route through installedSQL. installedFormOf finds the row by the dynamic
// type of the node, so a row cannot be attached to the wrong wrapper.
var installedForms = map[reflect.Type]*installedForm{
	reflect.TypeFor[plan.InstalledAmcheckExpr]():                {invalidReference: "stuntgres: invalid stored amcheck reference", deparseNamespace: "stuntgres: missing amcheck namespace", storedNamespace: "stuntgres: missing amcheck namespace", customCall: true},
	reflect.TypeFor[plan.InstalledAutoincExpr]():                {invalidReference: "stuntgres: invalid stored autoinc reference", deparseNamespace: "stuntgres: missing autoinc namespace", storedNamespace: "stuntgres: missing autoinc namespace", customCall: false},
	reflect.TypeFor[plan.InstalledBtreeGiSTExpr]():              {invalidReference: "stuntgres: invalid stored btree_gist scalar reference", deparseNamespace: "stuntgres: missing btree_gist scalar function namespace", storedNamespace: "stuntgres: missing stored btree_gist scalar namespace", customCall: false},
	reflect.TypeFor[plan.InstalledConnectbyExpr]():              {invalidReference: "", deparseNamespace: "stuntgres: missing connectby namespace", storedNamespace: "stuntgres: missing stored connectby namespace", customCall: false},
	reflect.TypeFor[plan.InstalledCryptoExpr]():                 {invalidReference: "stuntgres: invalid stored crypto reference", deparseNamespace: "stuntgres: missing crypto function namespace", storedNamespace: "stuntgres: missing stored crypto namespace", customCall: false},
	reflect.TypeFor[plan.InstalledCubeExpr]():                   {invalidReference: "stuntgres: invalid stored cube reference", deparseNamespace: "stuntgres: missing cube function namespace", storedNamespace: "stuntgres: missing stored cube namespace", customCall: false},
	reflect.TypeFor[plan.InstalledCubeSpatialExpr]():            {invalidReference: "stuntgres: invalid stored cube spatial reference", deparseNamespace: "stuntgres: missing cube spatial function namespace", storedNamespace: "stuntgres: missing stored cube spatial namespace", customCall: false},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLDeleteExpr]():   {invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLInsertExpr]():   {invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLUpdateExpr]():   {invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},
	reflect.TypeFor[plan.InstalledDblinkConnectionExpr]():       {invalidReference: "stuntgres: invalid stored dblink reference", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: true},
	reflect.TypeFor[plan.InstalledDblinkGetPkeyExpr]():          {invalidReference: "", deparseNamespace: "stuntgres: missing dblink_get_pkey namespace", storedNamespace: "stuntgres: missing dblink_get_pkey namespace", customCall: false},
	reflect.TypeFor[plan.InstalledDblinkQueryExpr]():            {invalidReference: "", deparseNamespace: "stuntgres: missing dblink namespace", storedNamespace: "stuntgres: missing dblink namespace", customCall: false},
	reflect.TypeFor[plan.InstalledEarthExpr]():                  {invalidReference: "invalid stored earth reference", deparseNamespace: "missing earth function namespace", storedNamespace: "missing earth function namespace", customCall: false},
	reflect.TypeFor[plan.InstalledEarthPointExpr]():             {invalidReference: "stuntgres: invalid stored earth point reference", deparseNamespace: "stuntgres: missing earth point function namespace", storedNamespace: "stuntgres: missing stored earth point namespace", customCall: false},
	reflect.TypeFor[plan.InstalledLevenshteinExpr]():            {invalidReference: "stuntgres: invalid stored Levenshtein reference", deparseNamespace: "stuntgres: missing Levenshtein function namespace", storedNamespace: "stuntgres: missing stored Levenshtein namespace", customCall: false},
	reflect.TypeFor[plan.InstalledMetaphoneExpr]():              {invalidReference: "stuntgres: invalid stored Metaphone reference", deparseNamespace: "stuntgres: missing Metaphone function namespace", storedNamespace: "stuntgres: missing stored Metaphone namespace", customCall: false},
	reflect.TypeFor[plan.InstalledPageinspectExpr]():            {invalidReference: "stuntgres: invalid stored pageinspect reference", deparseNamespace: "stuntgres: missing pageinspect namespace", storedNamespace: "stuntgres: missing pageinspect namespace", customCall: true},
	reflect.TypeFor[plan.InstalledPgBuffercacheAggregateExpr](): {invalidReference: "stuntgres: invalid stored pg_buffercache aggregate reference", deparseNamespace: "stuntgres: missing pg_buffercache aggregate namespace", storedNamespace: "stuntgres: missing stored pg_buffercache aggregate namespace", customCall: false},
	reflect.TypeFor[plan.InstalledPgBuffercacheEvictionExpr]():  {invalidReference: "stuntgres: invalid stored pg_buffercache eviction reference", deparseNamespace: "stuntgres: missing pg_buffercache eviction namespace", storedNamespace: "stuntgres: missing stored pg_buffercache eviction namespace", customCall: false},
	reflect.TypeFor[plan.InstalledPgBuffercacheExpr]():          {invalidReference: "", deparseNamespace: "stuntgres: missing pg_buffercache namespace", storedNamespace: "stuntgres: missing stored pg_buffercache namespace", customCall: false},
	reflect.TypeFor[plan.InstalledPgFreespaceExpr]():            {invalidReference: "stuntgres: invalid stored pg_freespace reference", deparseNamespace: "stuntgres: missing pg_freespace namespace", storedNamespace: "stuntgres: missing pg_freespace namespace", customCall: true},
	reflect.TypeFor[plan.InstalledPgPrewarmExpr]():              {invalidReference: "stuntgres: invalid stored pg_prewarm reference", deparseNamespace: "stuntgres: missing pg_prewarm namespace", storedNamespace: "stuntgres: missing pg_prewarm namespace", customCall: true},
	reflect.TypeFor[plan.InstalledPgStatStatementsExpr]():       {invalidReference: "", deparseNamespace: "stuntgres: missing statement statistics namespace", storedNamespace: "stuntgres: missing stored statement statistics namespace", customCall: false},
	reflect.TypeFor[plan.InstalledPgStatStatementsResetExpr]():  {invalidReference: "", deparseNamespace: "stuntgres: missing statement statistics reset namespace", storedNamespace: "stuntgres: missing stored statement statistics reset namespace", customCall: true},
	reflect.TypeFor[plan.InstalledPgpArmorHeadersExpr]():        {invalidReference: "", deparseNamespace: "stuntgres: missing pgp_armor_headers namespace", storedNamespace: "stuntgres: missing stored pgp_armor_headers namespace", customCall: false},
	reflect.TypeFor[plan.InstalledPgrowlocksExpr]():             {invalidReference: "", deparseNamespace: "stuntgres: missing pgrowlocks namespace", storedNamespace: "stuntgres: missing stored pgrowlocks namespace", customCall: false},
	reflect.TypeFor[plan.InstalledPgstattupleExpr]():            {invalidReference: "stuntgres: invalid stored pgstattuple reference", deparseNamespace: "stuntgres: missing pgstattuple namespace", storedNamespace: "stuntgres: missing pgstattuple namespace", customCall: true},
	reflect.TypeFor[plan.InstalledPgstattupleStatsExpr]():       {invalidReference: "stuntgres: invalid stored pgstatindex reference", deparseNamespace: "stuntgres: missing pgstatindex namespace", storedNamespace: "stuntgres: missing pgstatindex namespace", customCall: true},
	reflect.TypeFor[plan.InstalledPgsurgeryExpr]():              {invalidReference: "stuntgres: invalid stored pg_surgery reference", deparseNamespace: "stuntgres: missing pg_surgery namespace", storedNamespace: "stuntgres: missing pg_surgery namespace", customCall: true},
	reflect.TypeFor[plan.InstalledPgvisibilityExpr]():           {invalidReference: "stuntgres: invalid stored pg_visibility reference", deparseNamespace: "stuntgres: missing pg_visibility namespace", storedNamespace: "stuntgres: missing pg_visibility namespace", customCall: true},
	reflect.TypeFor[plan.PostgresFDWConnectionExpr]():           {invalidReference: "stuntgres: invalid stored postgres_fdw connection reference", deparseNamespace: "stuntgres: missing postgres_fdw connection namespace", storedNamespace: "stuntgres: missing postgres_fdw connection namespace"},
	reflect.TypeFor[plan.InstalledSSLInfoExpr]():                {invalidReference: "stuntgres: invalid stored sslinfo reference", deparseNamespace: "stuntgres: missing sslinfo function namespace", storedNamespace: "stuntgres: missing stored sslinfo namespace", customCall: false},
	reflect.TypeFor[plan.InstalledSegIntervalExpr]():            {invalidReference: "stuntgres: invalid stored seg interval reference", deparseNamespace: "stuntgres: missing seg interval function namespace", storedNamespace: "stuntgres: missing stored seg interval namespace", customCall: false},
	reflect.TypeFor[plan.InstalledSoundexExpr]():                {invalidReference: "stuntgres: invalid stored Soundex reference", deparseNamespace: "stuntgres: missing Soundex function namespace", storedNamespace: "stuntgres: missing stored Soundex namespace", customCall: false},
	reflect.TypeFor[plan.InstalledTablefuncCrosstabExpr]():      {invalidReference: "", deparseNamespace: "stuntgres: missing crosstab namespace", storedNamespace: "stuntgres: missing stored crosstab namespace", customCall: false},
	reflect.TypeFor[plan.InstalledTablefuncNormalExpr]():        {invalidReference: "", deparseNamespace: "stuntgres: missing normal_rand namespace", storedNamespace: "stuntgres: missing stored normal_rand namespace", customCall: false},
	reflect.TypeFor[plan.InstalledUUIDOsspExpr]():               {invalidReference: "stuntgres: invalid stored uuid-ossp reference", deparseNamespace: "stuntgres: missing uuid-ossp function namespace", storedNamespace: "stuntgres: missing stored uuid-ossp namespace", customCall: false},
	reflect.TypeFor[plan.InstalledVerifyHeapamExpr]():           {invalidReference: "", deparseNamespace: "stuntgres: missing verify_heapam namespace", storedNamespace: "stuntgres: missing stored verify_heapam namespace", customCall: false},
	reflect.TypeFor[plan.InstalledXML2XPathTableExpr]():         {invalidReference: "", deparseNamespace: "missing xpath_table namespace", storedNamespace: "missing stored xpath_table namespace", customCall: false},
}

// installedFormOf returns immutable diagnostics, never captured catalog authority.
func installedFormOf(node expr.Expr) *installedForm {
	return installedForms[reflect.TypeOf(node)]
}

// installedSQL preserves each installed wrapper's original validation and rendering order.
func (r *Deparser) installedSQL(
	ctx context.Context,
	node expr.Expr,
	form *installedForm,
	child func(expr.Expr) (string, error),
	identifier func(string) string,
) (string, error) {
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
	case plan.InstalledBtreeGiSTExpr:
		procedure, err := currentBtreeGiSTProcedure(n, r.Catalog)
		if err != nil {
			return "", err
		}
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(procedure.Name())
		if !regobj.NamedObjectVisible(r.Catalog, r.Path, procedure) {
			name = identifier(namespace.Name()) + "." + name
		}
		return function(name, n.Children(), true)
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
	case plan.PostgresFDWConnectionExpr:
		if !ReferenceEpochValid(r.Catalog, nil, n.Ref) {
			return "", errors.New(form.invalidReference)
		}
		procedure, err := currentPostgresFDWConnectionProcedure(n, r.Catalog)
		if err != nil {
			return "", err
		}
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		args := n.Args
		if n.Defaulted {
			args = nil
		}
		return function(name, args, true)
	case plan.InstalledDblinkQueryExpr:
		if err := ValidateInstalledDblinkQuery(n, r.Catalog); err != nil {
			return "", err
		}
		procedure, _ := r.Catalog.Procedure(n.Ref.Address)
		namespace, ok := r.Catalog.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.deparseNamespace)
		}
		name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
		return function(name, n.Children(), true)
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
func (r *ScalarRenderer) installedSQL(
	ctx context.Context,
	view catalog.Read,
	node expr.Expr,
	form *installedForm,
	child func(expr.Expr) (string, error),
) (string, error) {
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
	case plan.InstalledBtreeGiSTExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) {
			return "", errors.New(form.invalidReference)
		}
		procedure, err := currentBtreeGiSTProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		text := make([]string, len(n.Children()))
		for i, arg := range n.Children() {
			if text[i], err = r.distanceOperandSQL(ctx, view, arg); err != nil {
				return "", err
			}
		}
		return name + "(" + strings.Join(text, ", ") + ")", nil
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
	case plan.PostgresFDWConnectionExpr:
		if !ReferenceEpochValid(view, r.retainedConsumer(), n.Ref) {
			return "", errors.New(form.invalidReference)
		}
		procedure, err := currentPostgresFDWConnectionProcedure(n, view)
		if err != nil {
			return "", err
		}
		namespace, ok := view.Namespace(procedure.Namespace())
		if !ok {
			return "", errors.New(form.storedNamespace)
		}
		r.record(n.Ref)
		name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
		return r.functionSQL(ctx, view, name, n.Args)
	case plan.InstalledDblinkQueryExpr:
		if err := ValidateInstalledDblinkQuery(n, view); err != nil {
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
