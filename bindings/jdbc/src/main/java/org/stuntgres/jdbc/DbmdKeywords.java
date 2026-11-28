package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The metadata chain's SQL keyword list and JDBC escape function lists. The four function
 * lists are literals and take no lock; the keyword list is computed on first use, kept for
 * the life of the metadata object and computed under the connection lock.
 */
abstract class DbmdKeywords extends DbmdIdentifiers {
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

    private String sqlKeywords;

    DbmdKeywords(PgConnection connection) {
        super(connection);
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
                try (ResultSet rows = query(SQL_KEYWORDS_SQL, EXCLUDED_KEYWORDS_ARRAY)) {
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