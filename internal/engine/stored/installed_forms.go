package stored

import (
	"context"
	"errors"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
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
	validate     func(expr.Expr, catalog.Read) error
	procedure    func(expr.Expr, catalog.Read) (*catalog.Procedure, error)
}

func installedValidator[T expr.Expr](fn func(T, catalog.Read) error) func(expr.Expr, catalog.Read) error {
	return func(node expr.Expr, view catalog.Read) error { return fn(node.(T), view) }
}

func installedProcedureResolver[T expr.Expr](fn func(T, catalog.Read) (*catalog.Procedure, error)) func(expr.Expr, catalog.Read) (*catalog.Procedure, error) {
	return func(node expr.Expr, view catalog.Read) (*catalog.Procedure, error) { return fn(node.(T), view) }
}

// installedSpec is one installed wrapper's combined rendering and retag
// row. hasForm and hasRetag record which old registry listed the wrapper,
// because the two wrapper sets are not identical.
type installedSpec struct {
	installedForm
	stock    func(*catalog.Procedure) bool
	missing  string
	flags    uint8
	hasForm  bool
	hasRetag bool
}

// installedSpecs has one row per installed wrapper kind known to either the
// renderers or the retag walker, keyed by the wrapper's plan.InstalledKind.
// installedSpecOf finds the row by the node's kind, so a row cannot be
// attached to the wrong wrapper.
var installedSpecs map[plan.InstalledKind]*installedSpec

func init() {
	installedSpecs = map[plan.InstalledKind]*installedSpec{
		plan.InstalledKindAmcheck: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored amcheck reference",
				deparseNamespace: "stuntgres: missing amcheck namespace",
				storedNamespace:  "stuntgres: missing amcheck namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledAmcheck),
			},
			hasForm:  true,
			stock:    stockProvider(extension.AmcheckProviderOf, extension.StockAmcheck),
			missing:  "stuntgres: missing remapped amcheck function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindAutoinc: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored autoinc reference",
				deparseNamespace: "stuntgres: missing autoinc namespace",
				storedNamespace:  "stuntgres: missing autoinc namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledAutoinc),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped autoinc declaration",
			flags:    retagFromInfoRef,
			hasRetag: true,
		},
		plan.InstalledKindAutoprewarm: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored autoprewarm reference",
				deparseNamespace: "stuntgres: missing autoprewarm namespace",
				storedNamespace:  "stuntgres: missing autoprewarm namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledAutoprewarm),
				procedure:        installedProcedureResolver(currentAutoprewarmProcedure),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgPrewarmProviderOf, extension.StockPgPrewarm),
			missing:  "stuntgres: missing remapped autoprewarm function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindBtreeGiST: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored btree_gist scalar reference",
				deparseNamespace: "stuntgres: missing btree_gist scalar function namespace",
				storedNamespace:  "stuntgres: missing stored btree_gist scalar namespace",
				customCall:       false,
			},
			hasForm:  true,
			hasRetag: false,
		},
		plan.InstalledKindConnectby: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing connectby namespace",
				storedNamespace:  "stuntgres: missing stored connectby namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledConnectby),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped connectby function",
			hasRetag: true,
		},
		plan.InstalledKindCrypto: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored crypto reference",
				deparseNamespace: "stuntgres: missing crypto function namespace",
				storedNamespace:  "stuntgres: missing stored crypto namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledCrypto),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgcryptoProviderOf, extension.StockPgcrypto),
			missing:  "stuntgres: missing remapped crypto function",
			hasRetag: true,
		},
		plan.InstalledKindCube: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored cube reference",
				deparseNamespace: "stuntgres: missing cube function namespace",
				storedNamespace:  "stuntgres: missing stored cube namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledCube),
			},
			hasForm:  true,
			stock:    stockProvider(extension.CubeProviderOf, extension.StockCube),
			missing:  "stuntgres: missing remapped cube function",
			flags:    retagPropagateProcErr,
			hasRetag: true,
		},
		plan.InstalledKindCubeSpatial: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored cube spatial reference",
				deparseNamespace: "stuntgres: missing cube spatial function namespace",
				storedNamespace:  "stuntgres: missing stored cube spatial namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledCubeSpatial),
				procedure:        installedProcedureResolver(currentCubeSpatialProcedure),
			},
			hasForm:  true,
			stock:    stockProvider(extension.CubeProviderOf, extension.StockCube),
			missing:  "stuntgres: missing remapped cube spatial function",
			flags:    retagPropagateProcErr,
			hasRetag: true,
		},
		plan.InstalledKindDblinkAsync: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored dblink reference",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledDblinkAsync),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkBuildSQLDelete: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored dblink reference",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledDblinkBuildSQLDelete),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkBuildSQLInsert: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored dblink reference",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledDblinkBuildSQLInsert),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkBuildSQLUpdate: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored dblink reference",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledDblinkBuildSQLUpdate),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkConnection: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored dblink reference",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledDblinkConnection),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkCursor: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored dblink reference",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledDblinkCursor),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkFetch: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledDblinkFetch),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink_fetch function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkGetPkey: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing dblink_get_pkey namespace",
				storedNamespace:  "stuntgres: missing dblink_get_pkey namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledDblinkGetPkey),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped dblink_get_pkey function",
			hasRetag: true,
		},
		plan.InstalledKindDblinkGetResult: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledDblinkGetResult),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink_get_result function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkNotify: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing dblink_get_notify namespace",
				storedNamespace:  "stuntgres: missing dblink_get_notify namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledDblinkNotify),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped dblink_get_notify function",
			flags:    retagFromInfoRef,
			hasRetag: true,
		},
		plan.InstalledKindDblinkQuery: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing dblink namespace",
				storedNamespace:  "stuntgres: missing dblink namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledDblinkQuery),
			},
			hasForm:  true,
			stock:    stockProvider(extension.DblinkProviderOf, extension.StockDblink),
			missing:  "stuntgres: missing remapped dblink query function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindEarth: {
			installedForm: installedForm{
				invalidReference: "invalid stored earth reference",
				deparseNamespace: "missing earth function namespace",
				storedNamespace:  "missing earth function namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledEarth),
			},
			hasForm:  true,
			stock:    stockProvider(extension.EarthdistanceProviderOf, extension.StockEarthdistance),
			missing:  "missing remapped earth function",
			hasRetag: true,
		},
		plan.InstalledKindEarthPoint: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored earth point reference",
				deparseNamespace: "stuntgres: missing earth point function namespace",
				storedNamespace:  "stuntgres: missing stored earth point namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledEarthPoint),
				procedure:        installedProcedureResolver(currentEarthPointProcedure),
			},
			hasForm:  true,
			stock:    stockProvider(extension.EarthdistanceProviderOf, extension.StockEarthdistance),
			missing:  "stuntgres: missing remapped earth point function",
			flags:    retagPropagateProcErr,
			hasRetag: true,
		},
		plan.InstalledKindLevenshtein: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored Levenshtein reference",
				deparseNamespace: "stuntgres: missing Levenshtein function namespace",
				storedNamespace:  "stuntgres: missing stored Levenshtein namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledLevenshtein),
			},
			hasForm:  true,
			stock:    stockProvider(extension.FuzzystrmatchProviderOf, extension.StockFuzzystrmatch),
			missing:  "stuntgres: missing remapped Levenshtein function",
			hasRetag: true,
		},
		plan.InstalledKindMetaphone: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored Metaphone reference",
				deparseNamespace: "stuntgres: missing Metaphone function namespace",
				storedNamespace:  "stuntgres: missing stored Metaphone namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledMetaphone),
			},
			hasForm:  true,
			stock:    stockProvider(extension.FuzzystrmatchProviderOf, extension.StockFuzzystrmatch),
			missing:  "stuntgres: missing remapped Metaphone function",
			hasRetag: true,
		},
		plan.InstalledKindPageinspect: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pageinspect reference",
				deparseNamespace: "stuntgres: missing pageinspect namespace",
				storedNamespace:  "stuntgres: missing pageinspect namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPageinspect),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PageinspectProviderOf, extension.StockPageinspect),
			missing:  "stuntgres: missing remapped pageinspect function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgBuffercache: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing pg_buffercache namespace",
				storedNamespace:  "stuntgres: missing stored pg_buffercache namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledPgBuffercache),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped pg_buffercache function",
			hasRetag: true,
		},
		plan.InstalledKindPgBuffercacheAggregate: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pg_buffercache aggregate reference",
				deparseNamespace: "stuntgres: missing pg_buffercache aggregate namespace",
				storedNamespace:  "stuntgres: missing stored pg_buffercache aggregate namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledPgBuffercacheAggregate),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgBuffercacheProviderOf, extension.StockPgBuffercache),
			missing:  "stuntgres: missing remapped pg_buffercache aggregate function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgBuffercacheEviction: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pg_buffercache eviction reference",
				deparseNamespace: "stuntgres: missing pg_buffercache eviction namespace",
				storedNamespace:  "stuntgres: missing stored pg_buffercache eviction namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledPgBuffercacheEviction),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgBuffercacheProviderOf, extension.StockPgBuffercache),
			missing:  "stuntgres: missing remapped pg_buffercache eviction function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgFreespace: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pg_freespace reference",
				deparseNamespace: "stuntgres: missing pg_freespace namespace",
				storedNamespace:  "stuntgres: missing pg_freespace namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPgFreespace),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgFreespaceProviderOf, extension.StockPgFreespace),
			missing:  "stuntgres: missing remapped pg_freespace function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgPrewarm: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pg_prewarm reference",
				deparseNamespace: "stuntgres: missing pg_prewarm namespace",
				storedNamespace:  "stuntgres: missing pg_prewarm namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPgPrewarm),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgPrewarmProviderOf, extension.StockPgPrewarm),
			missing:  "stuntgres: missing remapped pg_prewarm function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgStatStatements: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing statement statistics namespace",
				storedNamespace:  "stuntgres: missing stored statement statistics namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledPgStatStatements),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped statement statistics function",
			hasRetag: true,
		},
		plan.InstalledKindPgStatStatementsReset: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing statement statistics reset namespace",
				storedNamespace:  "stuntgres: missing stored statement statistics reset namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPgStatStatementsReset),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped statement statistics reset function",
			flags:    retagFromInfoRef,
			hasRetag: true,
		},
		plan.InstalledKindPgpArmorHeaders: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing pgp_armor_headers namespace",
				storedNamespace:  "stuntgres: missing stored pgp_armor_headers namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledPgpArmorHeaders),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped pgp_armor_headers function",
			hasRetag: true,
		},
		plan.InstalledKindPgrowlocks: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing pgrowlocks namespace",
				storedNamespace:  "stuntgres: missing stored pgrowlocks namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledPgrowlocks),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped pgrowlocks function",
			hasRetag: true,
		},
		plan.InstalledKindPgstattuple: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pgstattuple reference",
				deparseNamespace: "stuntgres: missing pgstattuple namespace",
				storedNamespace:  "stuntgres: missing pgstattuple namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPgstattuple),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgstattupleProviderOf, extension.StockPgstattuple),
			missing:  "stuntgres: missing remapped pgstattuple function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgstattupleStats: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pgstatindex reference",
				deparseNamespace: "stuntgres: missing pgstatindex namespace",
				storedNamespace:  "stuntgres: missing pgstatindex namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPgstattupleStats),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgstattupleProviderOf, extension.StockPgstattuple),
			missing:  "stuntgres: missing remapped pgstatindex function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgsurgery: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pg_surgery reference",
				deparseNamespace: "stuntgres: missing pg_surgery namespace",
				storedNamespace:  "stuntgres: missing pg_surgery namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPgsurgery),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgsurgeryProviderOf, extension.StockPgsurgery),
			missing:  "stuntgres: missing remapped pg_surgery function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPgvisibility: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored pg_visibility reference",
				deparseNamespace: "stuntgres: missing pg_visibility namespace",
				storedNamespace:  "stuntgres: missing pg_visibility namespace",
				customCall:       true,
				validate:         installedValidator(ValidateInstalledPgvisibility),
			},
			hasForm:  true,
			stock:    stockProvider(extension.PgvisibilityProviderOf, extension.StockPgvisibility),
			missing:  "stuntgres: missing remapped pg_visibility function",
			flags:    retagSyncRef,
			hasRetag: true,
		},
		plan.InstalledKindPostgresFDWConnection: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored postgres_fdw connection reference",
				deparseNamespace: "stuntgres: missing postgres_fdw connection namespace",
				storedNamespace:  "stuntgres: missing postgres_fdw connection namespace",
			},
			hasForm:  true,
			hasRetag: false,
		},
		plan.InstalledKindSSLInfo: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored sslinfo reference",
				deparseNamespace: "stuntgres: missing sslinfo function namespace",
				storedNamespace:  "stuntgres: missing stored sslinfo namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledSSLInfo),
			},
			hasForm:  true,
			stock:    stockProvider(extension.SSLInfoProviderOf, extension.StockSSLInfo),
			missing:  "stuntgres: missing remapped sslinfo function",
			hasRetag: true,
		},
		plan.InstalledKindSegInterval: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored seg interval reference",
				deparseNamespace: "stuntgres: missing seg interval function namespace",
				storedNamespace:  "stuntgres: missing stored seg interval namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledSegInterval),
				procedure:        installedProcedureResolver(currentSegIntervalProcedure),
			},
			hasForm:  true,
			stock:    stockProvider(extension.SegProviderOf, extension.StockSeg),
			missing:  "stuntgres: missing remapped seg interval function",
			flags:    retagPropagateProcErr,
			hasRetag: true,
		},
		plan.InstalledKindSoundex: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored Soundex reference",
				deparseNamespace: "stuntgres: missing Soundex function namespace",
				storedNamespace:  "stuntgres: missing stored Soundex namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledSoundex),
			},
			hasForm:  true,
			stock:    stockProvider(extension.FuzzystrmatchProviderOf, extension.StockFuzzystrmatch),
			missing:  "stuntgres: missing remapped Soundex function",
			hasRetag: true,
		},
		plan.InstalledKindTablefuncCrosstab: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing crosstab namespace",
				storedNamespace:  "stuntgres: missing stored crosstab namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledTablefuncCrosstab),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped crosstab function",
			hasRetag: true,
		},
		plan.InstalledKindTablefuncNormal: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing normal_rand namespace",
				storedNamespace:  "stuntgres: missing stored normal_rand namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledTablefuncNormal),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped normal_rand function",
			hasRetag: true,
		},
		plan.InstalledKindText: {
			hasForm:  false,
			missing:  "stuntgres: missing remapped installed function",
			hasRetag: true,
		},
		plan.InstalledKindUUIDOssp: {
			installedForm: installedForm{
				invalidReference: "stuntgres: invalid stored uuid-ossp reference",
				deparseNamespace: "stuntgres: missing uuid-ossp function namespace",
				storedNamespace:  "stuntgres: missing stored uuid-ossp namespace",
				customCall:       false,
				rejectsSubID:     true,
				validate:         installedValidator(ValidateInstalledUUIDOssp),
			},
			hasForm:  true,
			stock:    stockProvider(extension.UUIDOsspProviderOf, extension.StockUUIDOssp),
			missing:  "stuntgres: missing remapped uuid-ossp function",
			hasRetag: true,
		},
		plan.InstalledKindVerifyHeapam: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "stuntgres: missing verify_heapam namespace",
				storedNamespace:  "stuntgres: missing stored verify_heapam namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledVerifyHeapam),
			},
			hasForm:  true,
			missing:  "stuntgres: missing remapped verify_heapam function",
			hasRetag: true,
		},
		plan.InstalledKindXML2: {
			hasForm:  false,
			stock:    stockProvider(extension.XML2ProviderOf, extension.StockXML2),
			missing:  "stuntgres: missing remapped xml2 function",
			hasRetag: true,
		},
		plan.InstalledKindXML2XPathTable: {
			installedForm: installedForm{
				invalidReference: "",
				deparseNamespace: "missing xpath_table namespace",
				storedNamespace:  "missing stored xpath_table namespace",
				customCall:       false,
				validate:         installedValidator(ValidateInstalledXML2XPathTable),
			},
			hasForm:  true,
			missing:  "missing remapped xpath_table function",
			hasRetag: true,
		},
	}
}

// installedSpecOf returns the row for node's installed kind, or nil when the
// node has no kind or no row.
func installedSpecOf(node expr.Expr) *installedSpec {
	kind, ok := plan.InstalledKindOf(node)
	if !ok {
		return nil
	}
	return installedSpecs[kind]
}

// installedFormOf returns immutable diagnostics, never captured catalog authority.
func installedFormOf(node expr.Expr) *installedForm {
	spec := installedSpecOf(node)
	if spec == nil || !spec.hasForm {
		return nil
	}
	return &spec.installedForm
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
	case plan.InstalledDblinkGetResultExpr:
		return args[:copy(args[:], n.Args[:n.Count])]
	case plan.InstalledDblinkFetchExpr:
		return args[:copy(args[:], n.Args[:n.Count])]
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
	form := installedFormOf(wrapper)
	if form == nil {
		return nil, errors.New("stuntgres: missing installed wrapper rendering")
	}
	if form.procedure != nil {
		return form.procedure(wrapper, view)
	}
	if form.validate == nil {
		return nil, errors.New("stuntgres: missing installed wrapper rendering")
	}
	if err := form.validate(wrapper, view); err != nil {
		return nil, err
	}
	// A successful validator has checked that the ref and the captured procedure name one address.
	capture, _ := plan.InstalledCapture(wrapper)
	procedure, _ := view.Procedure(capture.Ref.Address)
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
	case plan.InstalledDblinkAsyncExpr:
		return installedCallListSQL(name, n.Children(), child)
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		return installedCallListSQL(name, n.Args[:], child)
	case plan.InstalledDblinkBuildSQLInsertExpr:
		return installedCallListSQL(name, n.Args[:], child)
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		return installedCallListSQL(name, n.Args[:], child)
	case plan.InstalledDblinkConnectionExpr:
		return installedCallListSQL(name, n.Children(), child)
	case plan.InstalledDblinkCursorExpr:
		return installedCallListSQL(name, n.Children(), child)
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

func installedCallListSQL(name string, args []expr.Expr, render func(expr.Expr) (string, error)) (string, error) {
	var out strings.Builder
	out.WriteString(name)
	out.WriteByte('(')
	for i, arg := range args {
		if i != 0 {
			out.WriteString(", ")
		}
		text, err := render(arg)
		if err != nil {
			return "", err
		}
		out.WriteString(text)
	}
	out.WriteByte(')')
	return out.String(), nil
}
