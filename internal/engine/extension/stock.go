package extension

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
)

// StockExtension is one row of the stock table.
type StockExtension struct {
	// Name is the CREATE EXTENSION name the provider is registered under.
	Name string
	// Provider is the extension provider. Catalog members hold this pointer
	// as their implementation.
	Provider Installer
	// Family is the bind family of the provider's installed routines, or 0
	// when no function binds through functions.Binder.InstalledRoutine.
	Family functions.Extension
}

// stock is the stock table: every stock extension, in registration order.
// It is the only list of them. Add a stock extension by adding a row.
var stock = [...]StockExtension{
	{Name: "plpgsql", Provider: StockPLpgSQL},
	{Name: "tcn", Provider: StockTcn, Family: functions.TcnExtension},
	{Name: "refint", Provider: StockRefint},
	{Name: "moddatetime", Provider: StockModdatetime},
	{Name: "bloom", Provider: StockBloom},
	{Name: "btree_gin", Provider: StockBtreeGin},
	{Name: "btree_gist", Provider: StockBtreeGiST},
	{Name: "dblink", Provider: StockDblink, Family: functions.DblinkExtension},
	{Name: "xml2", Provider: StockXML2, Family: functions.XML2Extension},
	{Name: "tsm_system_rows", Provider: StockSystemRows},
	{Name: "pg_surgery", Provider: StockPgsurgery, Family: functions.PgsurgeryExtension},
	{Name: "pg_buffercache", Provider: StockPgBuffercache, Family: functions.PgBuffercacheExtension},
	{Name: "tsm_system_time", Provider: stockSystemTime},
	{Name: "file_fdw", Provider: StockFileFDW},
	{Name: "postgres_fdw", Provider: StockPostgresFDW},
	{Name: "pg_prewarm", Provider: StockPgPrewarm, Family: functions.PgPrewarmExtension},
	{Name: "autoinc", Provider: StockAutoinc, Family: functions.AutoincExtension},
	{Name: "insert_username", Provider: StockInsertUsername},
	{Name: "pageinspect", Provider: StockPageinspect, Family: functions.PageinspectExtension},
	{Name: "pgstattuple", Provider: StockPgstattuple, Family: functions.PgstattupleExtension},
	{Name: "pg_visibility", Provider: StockPgvisibility, Family: functions.PgvisibilityExtension},
	{Name: "pg_freespacemap", Provider: StockPgFreespace, Family: functions.PgFreespaceExtension},
	{Name: "amcheck", Provider: StockAmcheck, Family: functions.AmcheckExtension},
	{Name: "hstore", Provider: StockHstore},
	{Name: "isn", Provider: StockIsn},
	{Name: "citext", Provider: StockCitext},
	{Name: "cube", Provider: StockCube, Family: functions.CubeExtension},
	{Name: "earthdistance", Provider: StockEarthdistance, Family: functions.EarthdistanceExtension},
	{Name: "lo", Provider: StockLo},
	{Name: "unaccent", Provider: StockUnaccent, Family: functions.UnaccentExtension},
	{Name: "dict_int", Provider: StockDictInt},
	{Name: "dict_xsyn", Provider: StockDictXsyn},
	{Name: "seg", Provider: StockSeg, Family: functions.SegExtension},
	{Name: "intarray", Provider: StockIntarray},
	{Name: "ltree", Provider: StockLtree},
	{Name: "fuzzystrmatch", Provider: StockFuzzystrmatch, Family: functions.FuzzystrmatchExtension},
	{Name: "pg_trgm", Provider: StockPgTrgm},
	{Name: "intagg", Provider: StockIntagg, Family: functions.IntaggExtension},
	{Name: "pgrowlocks", Provider: StockPgrowlocks, Family: functions.PgrowlocksExtension},
	{Name: "tablefunc", Provider: StockTablefunc, Family: functions.TablefuncExtension},
	{Name: "pgcrypto", Provider: StockPgcrypto, Family: functions.PgcryptoExtension},
	{Name: "uuid-ossp", Provider: StockUUIDOssp, Family: functions.UUIDOsspExtension},
	{Name: "sslinfo", Provider: StockSSLInfo, Family: functions.SSLInfoExtension},
	{Name: "pg_stat_statements", Provider: StockPgStatStatements, Family: functions.PgStatStatementsExtension},
	{Name: "vector", Provider: StockVector},
}

// Stock returns the stock table. Callers must not modify it.
func Stock() []StockExtension { return stock[:] }

// StockFamily returns the provider whose installed routines bind through
// family, or nil when no row of the stock table has that family.
func StockFamily(family functions.Extension) catalog.ExtensionImplementation {
	if family == 0 {
		return nil
	}
	for i := range stock {
		if stock[i].Family == family {
			return stock[i].Provider
		}
	}
	return nil
}

// BindsInstalledRoutines reports whether implementation is the provider of
// a stock-table row that has a bind family.
func BindsInstalledRoutines(implementation catalog.ExtensionImplementation) bool {
	for i := range stock {
		if stock[i].Family != 0 && implementation == catalog.ExtensionImplementation(stock[i].Provider) {
			return true
		}
	}
	return false
}
