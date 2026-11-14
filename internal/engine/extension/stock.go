package extension

// StockExtension is one row of the stock table.
type StockExtension struct {
	// Name is the CREATE EXTENSION name the provider is registered under.
	Name string
	// Provider is the extension provider. Catalog members hold this pointer
	// as their implementation.
	Provider Installer
}

// stock is the stock table: every stock extension, in registration order.
// It is the only list of them. Add a stock extension by adding a row.
var stock = [...]StockExtension{
	{Name: "plpgsql", Provider: StockPLpgSQL},
	{Name: "tcn", Provider: StockTcn},
	{Name: "refint", Provider: StockRefint},
	{Name: "moddatetime", Provider: StockModdatetime},
	{Name: "bloom", Provider: StockBloom},
	{Name: "btree_gin", Provider: StockBtreeGin},
	{Name: "dblink", Provider: StockDblink},
	{Name: "xml2", Provider: StockXML2},
	{Name: "tsm_system_rows", Provider: StockSystemRows},
	{Name: "pg_surgery", Provider: StockPgsurgery},
	{Name: "pg_buffercache", Provider: StockPgBuffercache},
	{Name: "tsm_system_time", Provider: StockSystemTime},
	{Name: "file_fdw", Provider: StockFileFDW},
	{Name: "postgres_fdw", Provider: StockPostgresFDW},
	{Name: "pg_prewarm", Provider: StockPgPrewarm},
	{Name: "autoinc", Provider: StockAutoinc},
	{Name: "insert_username", Provider: StockInsertUsername},
	{Name: "pageinspect", Provider: StockPageinspect},
	{Name: "pgstattuple", Provider: StockPgstattuple},
	{Name: "pg_visibility", Provider: StockPgvisibility},
	{Name: "pg_freespacemap", Provider: StockPgFreespace},
	{Name: "amcheck", Provider: StockAmcheck},
	{Name: "hstore", Provider: StockHstore},
	{Name: "isn", Provider: StockIsn},
	{Name: "citext", Provider: StockCitext},
	{Name: "cube", Provider: StockCube},
	{Name: "earthdistance", Provider: StockEarthdistance},
	{Name: "lo", Provider: StockLo},
	{Name: "unaccent", Provider: StockUnaccent},
	{Name: "dict_int", Provider: StockDictInt},
	{Name: "dict_xsyn", Provider: StockDictXsyn},
	{Name: "seg", Provider: StockSeg},
	{Name: "intarray", Provider: StockIntarray},
	{Name: "ltree", Provider: StockLtree},
	{Name: "fuzzystrmatch", Provider: StockFuzzystrmatch},
	{Name: "pg_trgm", Provider: StockPgTrgm},
	{Name: "intagg", Provider: StockIntagg},
	{Name: "pgrowlocks", Provider: StockPgrowlocks},
	{Name: "tablefunc", Provider: StockTablefunc},
	{Name: "pgcrypto", Provider: StockPgcrypto},
	{Name: "uuid-ossp", Provider: StockUUIDOssp},
	{Name: "sslinfo", Provider: StockSSLInfo},
	{Name: "pg_stat_statements", Provider: StockPgStatStatements},
}

// Stock returns the stock table. Callers must not modify it.
func Stock() []StockExtension { return stock[:] }
