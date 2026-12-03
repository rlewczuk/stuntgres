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
	// rejectsSubID: the stored renderer also rejects a ref with a sub-ID before validating.
	rejectsSubID bool
}

// installedForms has one row per installed wrapper type that the renderers
// route through installedSQL. installedFormOf finds the row by the dynamic
// type of the node, so a row cannot be attached to the wrong wrapper.
var installedForms = map[reflect.Type]*installedForm{
	reflect.TypeFor[plan.InstalledAmcheckExpr](): {
		invalidReference: "stuntgres: invalid stored amcheck reference",
		deparseNamespace: "stuntgres: missing amcheck namespace",
		storedNamespace:  "stuntgres: missing amcheck namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledAutoincExpr](): {
		invalidReference: "stuntgres: invalid stored autoinc reference",
		deparseNamespace: "stuntgres: missing autoinc namespace",
		storedNamespace:  "stuntgres: missing autoinc namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledBtreeGiSTExpr](): {
		invalidReference: "stuntgres: invalid stored btree_gist scalar reference",
		deparseNamespace: "stuntgres: missing btree_gist scalar function namespace",
		storedNamespace:  "stuntgres: missing stored btree_gist scalar namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledConnectbyExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing connectby namespace",
		storedNamespace:  "stuntgres: missing stored connectby namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledCryptoExpr](): {
		invalidReference: "stuntgres: invalid stored crypto reference",
		deparseNamespace: "stuntgres: missing crypto function namespace",
		storedNamespace:  "stuntgres: missing stored crypto namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledCubeExpr](): {
		invalidReference: "stuntgres: invalid stored cube reference",
		deparseNamespace: "stuntgres: missing cube function namespace",
		storedNamespace:  "stuntgres: missing stored cube namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledCubeSpatialExpr](): {
		invalidReference: "stuntgres: invalid stored cube spatial reference",
		deparseNamespace: "stuntgres: missing cube spatial function namespace",
		storedNamespace:  "stuntgres: missing stored cube spatial namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLDeleteExpr](): {
		invalidReference: "stuntgres: invalid stored dblink reference",
		deparseNamespace: "stuntgres: missing dblink namespace",
		storedNamespace:  "stuntgres: missing dblink namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLInsertExpr](): {
		invalidReference: "stuntgres: invalid stored dblink reference",
		deparseNamespace: "stuntgres: missing dblink namespace",
		storedNamespace:  "stuntgres: missing dblink namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLUpdateExpr](): {
		invalidReference: "stuntgres: invalid stored dblink reference",
		deparseNamespace: "stuntgres: missing dblink namespace",
		storedNamespace:  "stuntgres: missing dblink namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledDblinkConnectionExpr](): {
		invalidReference: "stuntgres: invalid stored dblink reference",
		deparseNamespace: "stuntgres: missing dblink namespace",
		storedNamespace:  "stuntgres: missing dblink namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledDblinkGetPkeyExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing dblink_get_pkey namespace",
		storedNamespace:  "stuntgres: missing dblink_get_pkey namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledDblinkQueryExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing dblink namespace",
		storedNamespace:  "stuntgres: missing dblink namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledEarthExpr](): {
		invalidReference: "invalid stored earth reference",
		deparseNamespace: "missing earth function namespace",
		storedNamespace:  "missing earth function namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledEarthPointExpr](): {
		invalidReference: "stuntgres: invalid stored earth point reference",
		deparseNamespace: "stuntgres: missing earth point function namespace",
		storedNamespace:  "stuntgres: missing stored earth point namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledLevenshteinExpr](): {
		invalidReference: "stuntgres: invalid stored Levenshtein reference",
		deparseNamespace: "stuntgres: missing Levenshtein function namespace",
		storedNamespace:  "stuntgres: missing stored Levenshtein namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledMetaphoneExpr](): {
		invalidReference: "stuntgres: invalid stored Metaphone reference",
		deparseNamespace: "stuntgres: missing Metaphone function namespace",
		storedNamespace:  "stuntgres: missing stored Metaphone namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledPageinspectExpr](): {
		invalidReference: "stuntgres: invalid stored pageinspect reference",
		deparseNamespace: "stuntgres: missing pageinspect namespace",
		storedNamespace:  "stuntgres: missing pageinspect namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledPgBuffercacheAggregateExpr](): {
		invalidReference: "stuntgres: invalid stored pg_buffercache aggregate reference",
		deparseNamespace: "stuntgres: missing pg_buffercache aggregate namespace",
		storedNamespace:  "stuntgres: missing stored pg_buffercache aggregate namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledPgBuffercacheEvictionExpr](): {
		invalidReference: "stuntgres: invalid stored pg_buffercache eviction reference",
		deparseNamespace: "stuntgres: missing pg_buffercache eviction namespace",
		storedNamespace:  "stuntgres: missing stored pg_buffercache eviction namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledPgBuffercacheExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing pg_buffercache namespace",
		storedNamespace:  "stuntgres: missing stored pg_buffercache namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledPgFreespaceExpr](): {
		invalidReference: "stuntgres: invalid stored pg_freespace reference",
		deparseNamespace: "stuntgres: missing pg_freespace namespace",
		storedNamespace:  "stuntgres: missing pg_freespace namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledPgPrewarmExpr](): {
		invalidReference: "stuntgres: invalid stored pg_prewarm reference",
		deparseNamespace: "stuntgres: missing pg_prewarm namespace",
		storedNamespace:  "stuntgres: missing pg_prewarm namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledPgStatStatementsExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing statement statistics namespace",
		storedNamespace:  "stuntgres: missing stored statement statistics namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledPgStatStatementsResetExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing statement statistics reset namespace",
		storedNamespace:  "stuntgres: missing stored statement statistics reset namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledPgpArmorHeadersExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing pgp_armor_headers namespace",
		storedNamespace:  "stuntgres: missing stored pgp_armor_headers namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledPgrowlocksExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing pgrowlocks namespace",
		storedNamespace:  "stuntgres: missing stored pgrowlocks namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledPgstattupleExpr](): {
		invalidReference: "stuntgres: invalid stored pgstattuple reference",
		deparseNamespace: "stuntgres: missing pgstattuple namespace",
		storedNamespace:  "stuntgres: missing pgstattuple namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledPgstattupleStatsExpr](): {
		invalidReference: "stuntgres: invalid stored pgstatindex reference",
		deparseNamespace: "stuntgres: missing pgstatindex namespace",
		storedNamespace:  "stuntgres: missing pgstatindex namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledPgsurgeryExpr](): {
		invalidReference: "stuntgres: invalid stored pg_surgery reference",
		deparseNamespace: "stuntgres: missing pg_surgery namespace",
		storedNamespace:  "stuntgres: missing pg_surgery namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.InstalledPgvisibilityExpr](): {
		invalidReference: "stuntgres: invalid stored pg_visibility reference",
		deparseNamespace: "stuntgres: missing pg_visibility namespace",
		storedNamespace:  "stuntgres: missing pg_visibility namespace",
		customCall:       true,
	},
	reflect.TypeFor[plan.PostgresFDWConnectionExpr](): {
		invalidReference: "stuntgres: invalid stored postgres_fdw connection reference",
		deparseNamespace: "stuntgres: missing postgres_fdw connection namespace",
		storedNamespace:  "stuntgres: missing postgres_fdw connection namespace",
	},
	reflect.TypeFor[plan.InstalledSSLInfoExpr](): {
		invalidReference: "stuntgres: invalid stored sslinfo reference",
		deparseNamespace: "stuntgres: missing sslinfo function namespace",
		storedNamespace:  "stuntgres: missing stored sslinfo namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledSegIntervalExpr](): {
		invalidReference: "stuntgres: invalid stored seg interval reference",
		deparseNamespace: "stuntgres: missing seg interval function namespace",
		storedNamespace:  "stuntgres: missing stored seg interval namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledSoundexExpr](): {
		invalidReference: "stuntgres: invalid stored Soundex reference",
		deparseNamespace: "stuntgres: missing Soundex function namespace",
		storedNamespace:  "stuntgres: missing stored Soundex namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledTablefuncCrosstabExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing crosstab namespace",
		storedNamespace:  "stuntgres: missing stored crosstab namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledTablefuncNormalExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing normal_rand namespace",
		storedNamespace:  "stuntgres: missing stored normal_rand namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledUUIDOsspExpr](): {
		invalidReference: "stuntgres: invalid stored uuid-ossp reference",
		deparseNamespace: "stuntgres: missing uuid-ossp function namespace",
		storedNamespace:  "stuntgres: missing stored uuid-ossp namespace",
		customCall:       false,
		rejectsSubID:     true,
	},
	reflect.TypeFor[plan.InstalledVerifyHeapamExpr](): {
		invalidReference: "",
		deparseNamespace: "stuntgres: missing verify_heapam namespace",
		storedNamespace:  "stuntgres: missing stored verify_heapam namespace",
		customCall:       false,
	},
	reflect.TypeFor[plan.InstalledXML2XPathTableExpr](): {
		invalidReference: "",
		deparseNamespace: "missing xpath_table namespace",
		storedNamespace:  "missing stored xpath_table namespace",
		customCall:       false,
	},
}

// installedFormOf returns immutable diagnostics, never captured catalog authority.
func installedFormOf(node expr.Expr) *installedForm {
	return installedForms[reflect.TypeOf(node)]
}

// installedSQL renders an installed wrapper for display. BtreeGiST and postgres_fdw keep their own
// rendering; every other wrapper is validated by installedNodeProcedure and rendered by name.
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
	}
	wrapper, ok := node.(plan.InstalledWrapper)
	if !ok {
		return "", errors.New("stuntgres: missing installed wrapper rendering")
	}
	procedure, err := installedNodeProcedure(wrapper, r.Catalog)
	if err != nil {
		return "", err
	}
	namespace, ok := r.Catalog.Namespace(procedure.Namespace())
	if !ok {
		return "", errors.New(form.deparseNamespace)
	}
	name := identifier(namespace.Name()) + "." + identifier(procedure.Name())
	if form.customCall {
		return installedCustomCallSQL(node, procedure, name, identifier, child)
	}
	var args installedCallArgs
	return function(name, args.children(wrapper), true)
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
	}
	wrapper, ok := node.(plan.InstalledWrapper)
	if !ok {
		return "", errors.New("stuntgres: missing installed wrapper rendering")
	}
	captured := wrapper.Captured()
	if form.invalidReference != "" && (!ReferenceEpochValid(view, r.retainedConsumer(), captured.Ref) ||
		form.rejectsSubID && captured.Ref.Address.SubID != 0 ||
		!r.sameRoutineDescriptor(view, captured.Ref.Address, captured.Procedure)) {
		return "", errors.New(form.invalidReference)
	}
	procedure, err := installedNodeProcedure(wrapper, view)
	if err != nil {
		return "", err
	}
	namespace, ok := view.Namespace(procedure.Namespace())
	if !ok {
		return "", errors.New(form.storedNamespace)
	}
	r.record(captured.Ref)
	name := catalog.QuoteIdentifier(namespace.Name()) + "." + catalog.QuoteIdentifier(procedure.Name())
	if form.customCall {
		return installedCustomCallSQL(node, procedure, name, catalog.QuoteIdentifier, child)
	}
	var args installedCallArgs
	return r.functionSQL(ctx, view, name, args.children(wrapper))
}

// installedCallArgs keeps singleton and fixed-array children on the caller's
// stack. Calling their Children methods through an interface would heap-allocate
// the returned backing array. VerifyHeapam has the largest fixed argument list.
type installedCallArgs [6]expr.Expr

func (args *installedCallArgs) children(wrapper plan.InstalledWrapper) []expr.Expr {
	switch n := wrapper.(type) {
	case plan.InstalledCubeSpatialExpr:
		return args[:copy(args[:], n.Args[:])]
	case plan.InstalledDblinkGetPkeyExpr:
		args[0] = n.Arg
		return args[:1]
	case plan.InstalledDblinkQueryExpr:
		return args[:copy(args[:], n.Args[:n.Count])]
	case plan.InstalledEarthPointExpr:
		return args[:copy(args[:], n.Args[:])]
	case plan.InstalledPgStatStatementsExpr:
		if n.ShowText == nil {
			return nil
		}
		args[0] = n.ShowText
		return args[:1]
	case plan.InstalledPgpArmorHeadersExpr:
		args[0] = n.Arg
		return args[:1]
	case plan.InstalledPgrowlocksExpr:
		args[0] = n.Arg
		return args[:1]
	case plan.InstalledSegIntervalExpr:
		return args[:copy(args[:], n.Args[:])]
	case plan.InstalledSSLInfoExpr:
		if n.Arg == nil {
			return nil
		}
		args[0] = n.Arg
		return args[:1]
	case plan.InstalledTablefuncNormalExpr:
		return args[:copy(args[:], n.Args[:])]
	case plan.InstalledVerifyHeapamExpr:
		return args[:copy(args[:], n.Args[:])]
	default:
		return wrapper.Children()
	}
}

// installedNodeProcedure validates an installed wrapper against view and returns its current
// procedure. Both renderers call it after their own reference checks.
func installedNodeProcedure(wrapper plan.InstalledWrapper, view catalog.Read) (*catalog.Procedure, error) {
	var err error
	switch n := wrapper.(type) {
	case plan.InstalledCubeSpatialExpr:
		return currentCubeSpatialProcedure(n, view)
	case plan.InstalledEarthPointExpr:
		return currentEarthPointProcedure(n, view)
	case plan.InstalledSegIntervalExpr:
		return currentSegIntervalProcedure(n, view)
	case plan.InstalledAmcheckExpr:
		err = ValidateInstalledAmcheck(n, view)
	case plan.InstalledAutoincExpr:
		err = ValidateInstalledAutoinc(n, view)
	case plan.InstalledConnectbyExpr:
		err = ValidateInstalledConnectby(n, view)
	case plan.InstalledCryptoExpr:
		err = ValidateInstalledCrypto(n, view)
	case plan.InstalledCubeExpr:
		err = ValidateInstalledCube(n, view)
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		err = ValidateInstalledDblinkBuildSQLDelete(n, view)
	case plan.InstalledDblinkBuildSQLInsertExpr:
		err = ValidateInstalledDblinkBuildSQLInsert(n, view)
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		err = ValidateInstalledDblinkBuildSQLUpdate(n, view)
	case plan.InstalledDblinkConnectionExpr:
		err = ValidateInstalledDblinkConnection(n, view)
	case plan.InstalledDblinkQueryExpr:
		err = ValidateInstalledDblinkQuery(n, view)
	case plan.InstalledDblinkGetPkeyExpr:
		err = ValidateInstalledDblinkGetPkey(n, view)
	case plan.InstalledEarthExpr:
		err = ValidateInstalledEarth(n, view)
	case plan.InstalledLevenshteinExpr:
		err = ValidateInstalledLevenshtein(n, view)
	case plan.InstalledMetaphoneExpr:
		err = ValidateInstalledMetaphone(n, view)
	case plan.InstalledPageinspectExpr:
		err = ValidateInstalledPageinspect(n, view)
	case plan.InstalledPgBuffercacheAggregateExpr:
		err = ValidateInstalledPgBuffercacheAggregate(n, view)
	case plan.InstalledPgBuffercacheEvictionExpr:
		err = ValidateInstalledPgBuffercacheEviction(n, view)
	case plan.InstalledPgBuffercacheExpr:
		err = ValidateInstalledPgBuffercache(n, view)
	case plan.InstalledPgFreespaceExpr:
		err = ValidateInstalledPgFreespace(n, view)
	case plan.InstalledPgPrewarmExpr:
		err = ValidateInstalledPgPrewarm(n, view)
	case plan.InstalledPgStatStatementsExpr:
		err = ValidateInstalledPgStatStatements(n, view)
	case plan.InstalledPgStatStatementsResetExpr:
		err = ValidateInstalledPgStatStatementsReset(n, view)
	case plan.InstalledPgpArmorHeadersExpr:
		err = ValidateInstalledPgpArmorHeaders(n, view)
	case plan.InstalledPgrowlocksExpr:
		err = ValidateInstalledPgrowlocks(n, view)
	case plan.InstalledPgstattupleExpr:
		err = ValidateInstalledPgstattuple(n, view)
	case plan.InstalledPgstattupleStatsExpr:
		err = ValidateInstalledPgstattupleStats(n, view)
	case plan.InstalledPgsurgeryExpr:
		err = ValidateInstalledPgsurgery(n, view)
	case plan.InstalledPgvisibilityExpr:
		err = ValidateInstalledPgvisibility(n, view)
	case plan.InstalledSSLInfoExpr:
		err = ValidateInstalledSSLInfo(n, view)
	case plan.InstalledSoundexExpr:
		err = ValidateInstalledSoundex(n, view)
	case plan.InstalledTablefuncCrosstabExpr:
		err = ValidateInstalledTablefuncCrosstab(n, view)
	case plan.InstalledTablefuncNormalExpr:
		err = ValidateInstalledTablefuncNormal(n, view)
	case plan.InstalledUUIDOsspExpr:
		err = ValidateInstalledUUIDOssp(n, view)
	case plan.InstalledVerifyHeapamExpr:
		err = ValidateInstalledVerifyHeapam(n, view)
	case plan.InstalledXML2XPathTableExpr:
		err = ValidateInstalledXML2XPathTable(n, view)
	default:
		return nil, errors.New("stuntgres: missing installed wrapper rendering")
	}
	if err != nil {
		return nil, err
	}
	// A successful validator has checked that the ref and the captured procedure name one address.
	procedure, _ := view.Procedure(wrapper.Captured().Ref.Address)
	return procedure, nil
}

// installedCustomCallSQL renders the wrappers whose call is not name(children...) (form.customCall).
func installedCustomCallSQL(
	node expr.Expr,
	procedure *catalog.Procedure,
	name string,
	quote func(string) string,
	child func(expr.Expr) (string, error),
) (string, error) {
	switch n := node.(type) {
	case plan.InstalledAmcheckExpr:
		return amcheckCallSQL(n, procedure, name, quote, child)
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		return dblinkDeleteCallSQL(n, name, child)
	case plan.InstalledDblinkBuildSQLInsertExpr:
		return dblinkInsertCallSQL(n, name, child)
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		return dblinkUpdateCallSQL(n, name, child)
	case plan.InstalledDblinkConnectionExpr:
		return dblinkConnectionCallSQL(n, name, child)
	case plan.InstalledPageinspectExpr:
		return pageinspectCallSQL(n, procedure, name, quote, child)
	case plan.InstalledPgFreespaceExpr:
		return pgFreespaceCallSQL(n, procedure, name, quote, child)
	case plan.InstalledPgPrewarmExpr:
		return pgPrewarmCallSQL(n, procedure, name, quote, child)
	case plan.InstalledPgStatStatementsResetExpr:
		return pgStatStatementsResetCallSQL(n, procedure, name, quote, child)
	case plan.InstalledPgstattupleExpr:
		return pgstattupleCallSQL(n, procedure, name, quote, child)
	case plan.InstalledPgstattupleStatsExpr:
		return pgstattupleStatsCallSQL(n, procedure, name, quote, child)
	case plan.InstalledPgsurgeryExpr:
		return pgsurgeryCallSQL(n, procedure, name, quote, child)
	case plan.InstalledPgvisibilityExpr:
		return pgvisibilityCallSQL(n, procedure, name, quote, child)
	}
	return "", errors.New("stuntgres: missing installed wrapper rendering")
}
