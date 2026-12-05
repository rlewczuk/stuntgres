package org.stuntgres.jdbc;

import java.io.IOException;
import java.io.InputStream;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.RowIdLifetime;
import java.sql.SQLException;
import java.util.Locale;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.pq.PqException;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Stuntgres implementation of JDBC database metadata. */
public final class PgDatabaseMetaData implements DatabaseMetaData {
    private static final String VERSION_RESOURCE = "/org/stuntgres/version.properties";

    private static final String DRIVER_VERSION = readVersion();
    private static final int DRIVER_MAJOR_VERSION = majorVersion(DRIVER_VERSION);
    private static final int DRIVER_MINOR_VERSION = minorVersion(DRIVER_VERSION);

    private static final String DEFAULT_ISOLATION_SQL =
            "SELECT s.setting FROM pg_catalog.pg_settings AS s WHERE s.name = ?";

    private static final String SQL_KEYWORDS_SQL =
            "SELECT string_agg(k.word, ',' ORDER BY k.word)"
                    + " FROM pg_catalog.pg_get_keywords() AS k"
                    + " WHERE k.word <> ALL (CAST(? AS text[]))";

    private static final String NUMERIC_FUNCTIONS =
            "abs,acos,asin,atan,atan2,ceiling,cos,cot,degrees,exp,floor,log,log10,mod,pi,"
                    + "power,radians,round,sign,sin,sqrt,tan,truncate";

    private static final String STRING_FUNCTIONS =
            "ascii,char,concat,lcase,left,length,ltrim,repeat,rtrim,space,substring,ucase,"
                    + "replace";

    private static final String SYSTEM_FUNCTIONS = "database,ifnull,user";

    private static final String TIME_DATE_FUNCTIONS =
            "curdate,curtime,dayname,dayofmonth,dayofweek,dayofyear,hour,minute,month,"
                    + "monthname,now,quarter,second,week,year,timestampadd";

    /**
     * The reserved and non-reserved words of ISO/IEC 9075-2:2003, 5.2, which the JDBC
     * specification excludes from the keyword answer. Written from the standard's
     * published word list, not from another driver.
     */
    private static final String[] EXCLUDED_KEYWORDS = {
        "a", "abs", "absolute", "action", "ada", "add", "admin", "after", "all", "allocate",
        "alter", "always", "and", "any", "are", "array", "as", "asc", "asensitive", "assertion",
        "assignment", "asymmetric", "at", "atomic", "attribute", "attributes", "authorization",
        "avg", "before", "begin", "bernoulli", "between", "bigint", "binary", "blob", "boolean",
        "both", "breadth", "by", "c", "call", "called", "cardinality", "cascade", "cascaded",
        "case", "cast", "catalog", "catalog_name", "ceil", "ceiling", "chain", "char",
        "char_length", "character", "character_length", "character_set_catalog",
        "character_set_name", "character_set_schema", "characteristics", "characters", "check",
        "checked", "class_origin", "clob", "close", "coalesce", "cobol", "code_units", "collate",
        "collation", "collation_catalog", "collation_name", "collation_schema", "collect", "column",
        "column_name", "command_function", "command_function_code", "commit", "committed",
        "condition", "condition_number", "connect", "connection_name", "constraint",
        "constraint_catalog", "constraint_name", "constraint_schema", "constraints", "constructors",
        "contains", "continue", "convert", "corr", "corresponding", "count", "covar_pop",
        "covar_samp", "create", "cross", "cube", "cume_dist", "current", "current_collation",
        "current_date", "current_default_transform_group", "current_path", "current_role",
        "current_time", "current_timestamp", "current_transform_group_for_type", "current_user",
        "cursor", "cursor_name", "cycle", "data", "date", "datetime_interval_code",
        "datetime_interval_precision", "day", "deallocate", "dec", "decimal", "declare", "default",
        "defaults", "deferrable", "deferred", "defined", "definer", "degree", "delete",
        "dense_rank", "depth", "deref", "derived", "desc", "describe", "descriptor",
        "deterministic", "diagnostics", "disconnect", "dispatch", "distinct", "domain", "double",
        "drop", "dynamic", "dynamic_function", "dynamic_function_code", "each", "element", "else",
        "end", "equals", "escape", "every", "except", "exception", "exclude", "excluding", "exec",
        "execute", "exists", "exp", "external", "extract", "false", "fetch", "filter", "final",
        "first", "float", "floor", "following", "for", "foreign", "fortran", "found", "free",
        "from", "full", "function", "fusion", "g", "general", "get", "global", "go", "goto",
        "grant", "granted", "group", "grouping", "having", "hierarchy", "hold", "hour", "identity",
        "immediate", "implementation", "in", "including", "increment", "indicator", "initially",
        "inner", "inout", "input", "insensitive", "insert", "instance", "instantiable", "int",
        "integer", "intersect", "intersection", "interval", "into", "invoker", "is", "isolation",
        "join", "k", "key", "key_member", "key_type", "language", "large", "last", "lateral",
        "leading", "left", "length", "level", "like", "ln", "local", "localtime", "localtimestamp",
        "locator", "lower", "m", "map", "match", "matched", "max", "maxvalue", "member", "merge",
        "message_length", "message_octet_length", "message_text", "method", "min", "minute",
        "minvalue", "mod", "modifies", "module", "month", "more", "multiset", "mumps", "name",
        "names", "national", "natural", "nchar", "nclob", "nesting", "new", "next", "no", "none",
        "normalize", "normalized", "not", "null", "nullable", "nullif", "nulls", "number",
        "numeric", "object", "octet_length", "octets", "of", "old", "on", "only", "open", "option",
        "options", "or", "order", "ordering", "ordinality", "others", "out", "outer", "output",
        "over", "overlaps", "overlay", "overriding", "pad", "parameter", "parameter_mode",
        "parameter_name", "parameter_ordinal_position", "parameter_specific_catalog",
        "parameter_specific_name", "parameter_specific_schema", "partial", "partition", "pascal",
        "path", "percent_rank", "percentile_cont", "percentile_disc", "placing", "pli", "position",
        "power", "preceding", "precision", "prepare", "preserve", "primary", "prior", "privileges",
        "procedure", "public", "range", "rank", "read", "reads", "real", "recursive", "ref",
        "references", "referencing", "regr_avgx", "regr_avgy", "regr_count", "regr_intercept",
        "regr_r2", "regr_slope", "regr_sxx", "regr_sxy", "regr_syy", "relative", "release",
        "repeatable", "restart", "result", "return", "returned_cardinality", "returned_length",
        "returned_octet_length", "returned_sqlstate", "returns", "revoke", "right", "role",
        "rollback", "rollup", "routine", "routine_catalog", "routine_name", "routine_schema", "row",
        "row_count", "row_number", "rows", "savepoint", "scale", "schema", "schema_name",
        "scope_catalog", "scope_name", "scope_schema", "scroll", "search", "second", "section",
        "security", "select", "self", "sensitive", "sequence", "serializable", "server_name",
        "session", "session_user", "set", "sets", "similar", "simple", "size", "smallint", "some",
        "source", "space", "specific", "specific_name", "specifictype", "sql", "sqlexception",
        "sqlstate", "sqlwarning", "sqrt", "start", "state", "statement", "static", "stddev_pop",
        "stddev_samp", "structure", "style", "subclass_origin", "submultiset", "substring", "sum",
        "symmetric", "system", "system_user", "table", "table_name", "tablesample", "temporary",
        "then", "ties", "time", "timestamp", "timezone_hour", "timezone_minute", "to",
        "top_level_count", "trailing", "transaction", "transaction_active",
        "transactions_committed", "transactions_rolled_back", "transform", "transforms",
        "translate", "translation", "treat", "trigger", "trigger_catalog", "trigger_name",
        "trigger_schema", "trim", "true", "type", "uescape", "unbounded", "uncommitted", "under",
        "union", "unique", "unknown", "unnamed", "unnest", "update", "upper", "usage", "user",
        "user_defined_type_catalog", "user_defined_type_code", "user_defined_type_name",
        "user_defined_type_schema", "using", "value", "values", "var_pop", "var_samp", "varchar",
        "varying", "view", "when", "whenever", "where", "width_bucket", "window", "with", "within",
        "without", "work", "write", "year", "zone",
    };

    private static final String EXCLUDED_KEYWORDS_ARRAY = excludedKeywordsArray();

    private final PgConnection connection;
    final DbmdQueries queries;
    private final DbmdSchemas schemas;
    private final DbmdTables tables;
    private final DbmdColumns columns;
    private final DbmdKeys keys;
    private final DbmdForeignKeys foreignKeys;
    private final DbmdIndexes indexes;
    private final DbmdTypeInfo typeInfo;
    private final DbmdProcedures procedures;
    private final DbmdProcedureColumns procedureColumns;
    private final DbmdFunctions functions;
    private final DbmdFunctionColumns functionColumns;
    private final DbmdTablePrivileges tablePrivileges;
    private final DbmdColumnPrivileges columnPrivileges;
    private final DbmdUdt udt;
    private String sqlKeywords;

    PgDatabaseMetaData(PgConnection connection) {
        this.connection = connection;
        queries = new DbmdQueries(connection);
        schemas = new DbmdSchemas(connection, queries);
        tables = new DbmdTables(connection, queries);
        columns = new DbmdColumns(connection, queries);
        keys = new DbmdKeys(connection, queries);
        foreignKeys = new DbmdForeignKeys(connection, queries);
        indexes = new DbmdIndexes(connection, queries);
        typeInfo = new DbmdTypeInfo(connection, queries);
        procedures = new DbmdProcedures(connection, queries);
        procedureColumns = new DbmdProcedureColumns(connection, queries);
        functions = new DbmdFunctions(connection, queries);
        functionColumns = new DbmdFunctionColumns(connection, queries);
        tablePrivileges = new DbmdTablePrivileges(connection, queries);
        columnPrivileges = new DbmdColumnPrivileges(connection, queries);
        udt = new DbmdUdt(connection, queries);
    }

    @Override
    public ResultSet getSchemas() throws SQLException {
        return schemas.getSchemas();
    }

    @Override
    public ResultSet getSchemas(String catalog, String schemaPattern) throws SQLException {
        return schemas.getSchemas(catalog, schemaPattern);
    }

    @Override
    public ResultSet getCatalogs() throws SQLException {
        return schemas.getCatalogs();
    }

    @Override
    public ResultSet getTableTypes() throws SQLException {
        return schemas.getTableTypes();
    }

    @Override
    public ResultSet getTables(String catalog, String schemaPattern, String tableNamePattern,
            String[] types) throws SQLException {
        return tables.getTables(catalog, schemaPattern, tableNamePattern, types);
    }

    @Override
    public ResultSet getColumns(String catalog, String schemaPattern, String tableNamePattern,
            String columnNamePattern) throws SQLException {
        return columns.getColumns(catalog, schemaPattern, tableNamePattern, columnNamePattern);
    }

    @Override
    public ResultSet getPrimaryKeys(String catalog, String schema, String table)
            throws SQLException {
        return keys.getPrimaryKeys(catalog, schema, table);
    }

    @Override
    public ResultSet getBestRowIdentifier(String catalog, String schema, String table,
            int scope, boolean nullable) throws SQLException {
        return keys.getBestRowIdentifier(catalog, schema, table, scope, nullable);
    }

    @Override
    public ResultSet getVersionColumns(String catalog, String schema, String table)
            throws SQLException {
        return keys.getVersionColumns(catalog, schema, table);
    }

    @Override
    public ResultSet getImportedKeys(String catalog, String schema, String table)
            throws SQLException {
        return foreignKeys.getImportedKeys(catalog, schema, table);
    }

    @Override
    public ResultSet getExportedKeys(String catalog, String schema, String table)
            throws SQLException {
        return foreignKeys.getExportedKeys(catalog, schema, table);
    }

    @Override
    public ResultSet getCrossReference(String primaryCatalog, String primarySchema,
            String primaryTable, String foreignCatalog, String foreignSchema,
            String foreignTable) throws SQLException {
        return foreignKeys.getCrossReference(primaryCatalog, primarySchema, primaryTable,
                foreignCatalog, foreignSchema, foreignTable);
    }

    @Override
    public ResultSet getIndexInfo(String catalog, String schema, String tableName,
            boolean unique, boolean approximate) throws SQLException {
        return indexes.getIndexInfo(catalog, schema, tableName, unique, approximate);
    }

    @Override
    public ResultSet getTypeInfo() throws SQLException {
        return typeInfo.getTypeInfo();
    }

    @Override
    public ResultSet getProcedures(String catalog, String schemaPattern,
            String procedureNamePattern) throws SQLException {
        return procedures.getProcedures(catalog, schemaPattern, procedureNamePattern);
    }

    @Override
    public ResultSet getProcedureColumns(String catalog, String schemaPattern,
            String procedureNamePattern, String columnNamePattern) throws SQLException {
        return procedureColumns.getProcedureColumns(catalog, schemaPattern, procedureNamePattern,
                columnNamePattern);
    }

    @Override
    public ResultSet getFunctions(String catalog, String schemaPattern,
            String functionNamePattern) throws SQLException {
        return functions.getFunctions(catalog, schemaPattern, functionNamePattern);
    }

    @Override
    public ResultSet getFunctionColumns(String catalog, String schemaPattern,
            String functionNamePattern, String columnNamePattern) throws SQLException {
        return functionColumns.getFunctionColumns(catalog, schemaPattern, functionNamePattern,
                columnNamePattern);
    }

    @Override
    public ResultSet getTablePrivileges(String catalog, String schemaPattern,
            String tableNamePattern) throws SQLException {
        return tablePrivileges.getTablePrivileges(catalog, schemaPattern, tableNamePattern);
    }

    @Override
    public ResultSet getColumnPrivileges(String catalog, String schema, String table,
            String columnNamePattern) throws SQLException {
        return columnPrivileges.getColumnPrivileges(catalog, schema, table, columnNamePattern);
    }

    @Override
    public ResultSet getUDTs(String catalog, String schemaPattern, String typeNamePattern,
            int[] types) throws SQLException {
        return udt.getUDTs(catalog, schemaPattern, typeNamePattern, types);
    }

    @Override
    public ResultSet getClientInfoProperties() throws SQLException {
        return udt.getClientInfoProperties();
    }

    @Override
    public ResultSet getSuperTypes(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getSuperTypes(String, String, String)");
    }

    @Override
    public ResultSet getSuperTables(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getSuperTables(String, String, String)");
    }

    @Override
    public ResultSet getAttributes(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getAttributes(String, String, String, String)");
    }

    @Override
    public RowIdLifetime getRowIdLifetime() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getRowIdLifetime()");
    }

    @Override
    public ResultSet getPseudoColumns(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getPseudoColumns(String, String, String, String)");
    }

    private static String readVersion() {
        Properties version = new Properties();
        try (InputStream resource = PgDatabaseMetaData.class.getResourceAsStream(VERSION_RESOURCE)) {
            if (resource == null) {
                throw new IOException("Missing " + VERSION_RESOURCE);
            }
            version.load(resource);
        } catch (IOException failure) {
            throw new IllegalStateException(failure);
        }
        return version.getProperty("version");
    }

    private static int majorVersion(String text) {
        int end = text.indexOf('.');
        return Integer.parseInt(text, 0, end, 10);
    }

    private static int minorVersion(String text) {
        int start = text.indexOf('.') + 1;
        int end = text.indexOf('.', start);
        return Integer.parseInt(text, start, end < 0 ? text.length() : end, 10);
    }

    @Override
    public String getDriverName() throws SQLException {
        return "stuntgres JDBC Driver";
    }

    @Override
    public String getDriverVersion() throws SQLException {
        return DRIVER_VERSION;
    }

    @Override
    public int getDriverMajorVersion() {
        return DRIVER_MAJOR_VERSION;
    }

    @Override
    public int getDriverMinorVersion() {
        return DRIVER_MINOR_VERSION;
    }

    @Override
    public String getURL() throws SQLException {
        return connection.url;
    }

    @Override
    public String getUserName() throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            String user = PGProperty.USER.getOrNull(connection.info);
            return user == null || user.isEmpty() ? "postgres" : user;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isReadOnly() throws SQLException {
        connection.lock.lock();
        try {
            return connection.isReadOnly();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public String getDatabaseProductName() throws SQLException {
        return "PostgreSQL";
    }

    @Override
    public String getDatabaseProductVersion() throws SQLException {
        connection.lock.lock();
        try {
            try {
                return connection.pq().parameterStatus("server_version");
            } catch (PqException problem) {
                throw connection.failure(problem);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getDatabaseMajorVersion() throws SQLException {
        connection.lock.lock();
        try {
            try {
                return connection.pq().serverVersion() / 10000;
            } catch (PqException problem) {
                throw connection.failure(problem);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getDatabaseMinorVersion() throws SQLException {
        connection.lock.lock();
        try {
            try {
                return connection.pq().serverVersion() % 10000;
            } catch (PqException problem) {
                throw connection.failure(problem);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getJDBCMajorVersion() throws SQLException {
        return 4;
    }

    @Override
    public int getJDBCMinorVersion() throws SQLException {
        return 2;
    }

    @Override
    public Connection getConnection() throws SQLException {
        return connection;
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        if (iface.isInstance(this)) {
            return iface.cast(this);
        }
        throw Errors.cannotUnwrap(iface);
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) throws SQLException {
        return iface.isInstance(this);
    }

    @Override
    public boolean nullsAreSortedHigh() {
        return true;
    }

    @Override
    public boolean nullsAreSortedLow() {
        return false;
    }

    @Override
    public boolean nullsAreSortedAtStart() {
        return false;
    }

    @Override
    public boolean nullsAreSortedAtEnd() {
        return false;
    }

    @Override
    public boolean supportsAlterTableWithAddColumn() {
        return true;
    }

    @Override
    public boolean supportsAlterTableWithDropColumn() {
        return true;
    }

    @Override
    public boolean supportsColumnAliasing() {
        return true;
    }

    @Override
    public boolean nullPlusNonNullIsNull() {
        return true;
    }

    @Override
    public boolean supportsConvert() {
        return false;
    }

    @Override
    public boolean supportsConvert(int fromType, int toType) {
        return false;
    }

    @Override
    public boolean supportsTableCorrelationNames() {
        return true;
    }

    @Override
    public boolean supportsDifferentTableCorrelationNames() {
        return false;
    }

    @Override
    public boolean supportsExpressionsInOrderBy() {
        return true;
    }

    @Override
    public boolean supportsOrderByUnrelated() {
        return true;
    }

    @Override
    public boolean supportsGroupBy() {
        return true;
    }

    @Override
    public boolean supportsGroupByUnrelated() {
        return true;
    }

    @Override
    public boolean supportsGroupByBeyondSelect() {
        return true;
    }

    @Override
    public boolean supportsLikeEscapeClause() {
        return true;
    }

    @Override
    public boolean supportsNonNullableColumns() {
        return true;
    }

    @Override
    public boolean supportsMinimumSQLGrammar() {
        return true;
    }

    @Override
    public boolean supportsCoreSQLGrammar() {
        return false;
    }

    @Override
    public boolean supportsExtendedSQLGrammar() {
        return false;
    }

    @Override
    public boolean supportsANSI92EntryLevelSQL() {
        return true;
    }

    @Override
    public boolean supportsANSI92IntermediateSQL() {
        return false;
    }

    @Override
    public boolean supportsANSI92FullSQL() {
        return false;
    }

    @Override
    public boolean supportsIntegrityEnhancementFacility() {
        return true;
    }

    @Override
    public boolean supportsOuterJoins() {
        return true;
    }

    @Override
    public boolean supportsFullOuterJoins() {
        return true;
    }

    @Override
    public boolean supportsLimitedOuterJoins() {
        return true;
    }

    @Override
    public boolean supportsSubqueriesInComparisons() {
        return true;
    }

    @Override
    public boolean supportsSubqueriesInExists() {
        return true;
    }

    @Override
    public boolean supportsSubqueriesInIns() {
        return true;
    }

    @Override
    public boolean supportsSubqueriesInQuantifieds() {
        return true;
    }

    @Override
    public boolean supportsCorrelatedSubqueries() {
        return true;
    }

    @Override
    public boolean supportsUnion() {
        return true;
    }

    @Override
    public boolean supportsUnionAll() {
        return true;
    }

    @Override
    public boolean allProceduresAreCallable() {
        return true;
    }

    @Override
    public boolean allTablesAreSelectable() {
        return true;
    }

    @Override
    public boolean usesLocalFiles() {
        return false;
    }

    @Override
    public boolean usesLocalFilePerTable() {
        return false;
    }

    @Override
    public boolean supportsMultipleResultSets() {
        return true;
    }

    @Override
    public boolean supportsMultipleTransactions() {
        return true;
    }

    @Override
    public boolean supportsPositionedDelete() {
        return false;
    }

    @Override
    public boolean supportsPositionedUpdate() {
        return false;
    }

    @Override
    public boolean supportsSelectForUpdate() {
        return true;
    }

    @Override
    public boolean supportsStoredProcedures() {
        return true;
    }

    @Override
    public boolean supportsOpenCursorsAcrossCommit() {
        return false;
    }

    @Override
    public boolean supportsOpenCursorsAcrossRollback() {
        return false;
    }

    @Override
    public boolean supportsOpenStatementsAcrossCommit() {
        return true;
    }

    @Override
    public boolean supportsOpenStatementsAcrossRollback() {
        return true;
    }

    @Override
    public boolean supportsTransactions() {
        return true;
    }

    @Override
    public boolean supportsTransactionIsolationLevel(int level) {
        return switch (level) {
            case Connection.TRANSACTION_READ_UNCOMMITTED, Connection.TRANSACTION_READ_COMMITTED,
                    Connection.TRANSACTION_REPEATABLE_READ,
                    Connection.TRANSACTION_SERIALIZABLE -> true;
            default -> false;
        };
    }

    @Override
    public boolean supportsDataDefinitionAndDataManipulationTransactions() {
        return true;
    }

    @Override
    public boolean supportsDataManipulationTransactionsOnly() {
        return false;
    }

    @Override
    public boolean dataDefinitionCausesTransactionCommit() {
        return false;
    }

    @Override
    public boolean dataDefinitionIgnoredInTransactions() {
        return false;
    }

    @Override
    public boolean supportsResultSetType(int type) {
        if (type == ResultSet.TYPE_SCROLL_SENSITIVE) {
            return false;
        }
        return true;
    }

    @Override
    public boolean supportsResultSetConcurrency(int type, int concurrency) {
        if (type == ResultSet.TYPE_SCROLL_SENSITIVE) {
            return false;
        }
        return true;
    }

    @Override
    public boolean ownUpdatesAreVisible(int type) {
        return true;
    }

    @Override
    public boolean ownDeletesAreVisible(int type) {
        return true;
    }

    @Override
    public boolean ownInsertsAreVisible(int type) {
        return true;
    }

    @Override
    public boolean othersUpdatesAreVisible(int type) {
        return false;
    }

    @Override
    public boolean othersDeletesAreVisible(int type) {
        return false;
    }

    @Override
    public boolean othersInsertsAreVisible(int type) {
        return false;
    }

    @Override
    public boolean updatesAreDetected(int type) {
        return false;
    }

    @Override
    public boolean deletesAreDetected(int type) {
        return false;
    }

    @Override
    public boolean insertsAreDetected(int type) {
        return false;
    }

    @Override
    public boolean supportsBatchUpdates() {
        return true;
    }

    @Override
    public boolean supportsSavepoints() {
        return true;
    }

    @Override
    public boolean supportsNamedParameters() {
        return false;
    }

    @Override
    public boolean supportsMultipleOpenResults() {
        return false;
    }

    @Override
    public boolean supportsGetGeneratedKeys() {
        return true;
    }

    @Override
    public boolean supportsResultSetHoldability(int holdability) {
        return true;
    }

    @Override
    public int getResultSetHoldability() {
        return 1; // HOLD_CURSORS_OVER_COMMIT
    }

    @Override
    public boolean locatorsUpdateCopy() {
        return true;
    }

    @Override
    public boolean supportsStatementPooling() {
        return false;
    }

    @Override
    public boolean supportsStoredFunctionsUsingCallSyntax() {
        return true;
    }

    @Override
    public boolean autoCommitFailureClosesAllResultSets() {
        return false;
    }

    @Override
    public boolean generatedKeyAlwaysReturned() {
        return true;
    }

    @Override
    public boolean supportsRefCursors() {
        return true;
    }

    @Override
    public int getMaxBinaryLiteralLength() {
        return 0;
    }

    @Override
    public int getMaxCharLiteralLength() {
        return 0;
    }

    @Override
    public int getMaxColumnsInGroupBy() {
        return 0;
    }

    @Override
    public int getMaxColumnsInOrderBy() {
        return 0;
    }

    @Override
    public int getMaxColumnsInSelect() {
        return 0;
    }

    @Override
    public int getMaxColumnsInTable() {
        return 1600;
    }

    @Override
    public int getMaxConnections() {
        return 8192;
    }

    @Override
    public int getMaxIndexLength() {
        return 0;
    }

    @Override
    public int getMaxRowSize() {
        return 1073741824;
    }

    @Override
    public boolean doesMaxRowSizeIncludeBlobs() {
        return false;
    }

    @Override
    public int getMaxStatementLength() {
        return 0;
    }

    @Override
    public int getMaxStatements() {
        return 0;
    }

    @Override
    public int getMaxTablesInSelect() {
        return 0;
    }

    private int nameLength() throws SQLException {
        connection.lock.lock();
        try {
            return queries.maxNameLength();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getMaxColumnNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxCursorNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxSchemaNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxProcedureNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxCatalogNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxTableNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxUserNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxColumnsInIndex() throws SQLException {
        connection.lock.lock();
        try {
            return queries.maxIndexKeys();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getDefaultTransactionIsolation() throws SQLException {
        connection.lock.lock();
        try (ResultSet rows = queries.query(DEFAULT_ISOLATION_SQL, "default_transaction_isolation")) {
            if (!rows.next()) {
                throw new PSQLException(
                        "No default_transaction_isolation setting was found.",
                        PSQLState.UNEXPECTED_ERROR);
            }
            String setting = rows.getString(1);
            if (setting == null) {
                throw new PSQLException(
                        "The default_transaction_isolation setting is null.",
                        PSQLState.UNEXPECTED_ERROR);
            }
            switch (setting.toLowerCase(Locale.ROOT)) {
                case "read uncommitted":
                    return Connection.TRANSACTION_READ_UNCOMMITTED;
                case "repeatable read":
                    return Connection.TRANSACTION_REPEATABLE_READ;
                case "serializable":
                    return Connection.TRANSACTION_SERIALIZABLE;
                default:
                    return Connection.TRANSACTION_READ_COMMITTED;
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean supportsMixedCaseIdentifiers() throws SQLException {
        return false;
    }

    @Override
    public boolean storesUpperCaseIdentifiers() throws SQLException {
        return false;
    }

    @Override
    public boolean storesLowerCaseIdentifiers() throws SQLException {
        return true;
    }

    @Override
    public boolean storesMixedCaseIdentifiers() throws SQLException {
        return false;
    }

    @Override
    public boolean supportsMixedCaseQuotedIdentifiers() throws SQLException {
        return true;
    }

    @Override
    public boolean storesUpperCaseQuotedIdentifiers() throws SQLException {
        return false;
    }

    @Override
    public boolean storesLowerCaseQuotedIdentifiers() throws SQLException {
        return false;
    }

    @Override
    public boolean storesMixedCaseQuotedIdentifiers() throws SQLException {
        return false;
    }

    @Override
    public String getIdentifierQuoteString() throws SQLException {
        return "\"";
    }

    @Override
    public String getSearchStringEscape() throws SQLException {
        return "\\";
    }

    @Override
    public String getExtraNameCharacters() throws SQLException {
        return "";
    }

    @Override
    public String getSchemaTerm() throws SQLException {
        return "schema";
    }

    @Override
    public String getProcedureTerm() throws SQLException {
        return "function";
    }

    @Override
    public String getCatalogTerm() throws SQLException {
        return "database";
    }

    @Override
    public boolean isCatalogAtStart() throws SQLException {
        return true;
    }

    @Override
    public String getCatalogSeparator() throws SQLException {
        return ".";
    }

    @Override
    public boolean supportsSchemasInDataManipulation() throws SQLException {
        return true;
    }

    @Override
    public boolean supportsSchemasInProcedureCalls() throws SQLException {
        return true;
    }

    @Override
    public boolean supportsSchemasInTableDefinitions() throws SQLException {
        return true;
    }

    @Override
    public boolean supportsSchemasInIndexDefinitions() throws SQLException {
        return true;
    }

    @Override
    public boolean supportsSchemasInPrivilegeDefinitions() throws SQLException {
        return true;
    }

    @Override
    public boolean supportsCatalogsInDataManipulation() throws SQLException {
        return false;
    }

    @Override
    public boolean supportsCatalogsInProcedureCalls() throws SQLException {
        return false;
    }

    @Override
    public boolean supportsCatalogsInTableDefinitions() throws SQLException {
        return false;
    }

    @Override
    public boolean supportsCatalogsInIndexDefinitions() throws SQLException {
        return false;
    }

    @Override
    public boolean supportsCatalogsInPrivilegeDefinitions() throws SQLException {
        return false;
    }

    @Override
    public int getSQLStateType() throws SQLException {
        return 2;
    }

    private static String excludedKeywordsArray() {
        StringBuilder array = new StringBuilder("{");
        for (int i = 0; i < EXCLUDED_KEYWORDS.length; i++) {
            if (i > 0) {
                array.append(',');
            }
            array.append('"').append(EXCLUDED_KEYWORDS[i]).append('"');
        }
        return array.append('}').toString();
    }

    @Override
    public String getSQLKeywords() throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (sqlKeywords == null) {
                try (ResultSet rows = queries.query(SQL_KEYWORDS_SQL, EXCLUDED_KEYWORDS_ARRAY)) {
                    if (!rows.next()) {
                        throw new PSQLException(
                                "No SQL keyword list was returned by the server.",
                                PSQLState.UNEXPECTED_ERROR);
                    }
                    String keywords = rows.getString(1);
                    if (keywords == null) {
                        throw new PSQLException(
                                "The SQL keyword list returned by the server is null.",
                                PSQLState.UNEXPECTED_ERROR);
                    }
                    sqlKeywords = keywords;
                }
            }
            return sqlKeywords;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public String getNumericFunctions() throws SQLException {
        return NUMERIC_FUNCTIONS;
    }

    @Override
    public String getStringFunctions() throws SQLException {
        return STRING_FUNCTIONS;
    }

    @Override
    public String getSystemFunctions() throws SQLException {
        return SYSTEM_FUNCTIONS;
    }

    @Override
    public String getTimeDateFunctions() throws SQLException {
        return TIME_DATE_FUNCTIONS;
    }
}
