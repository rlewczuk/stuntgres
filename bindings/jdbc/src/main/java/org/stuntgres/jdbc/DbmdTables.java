package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;

/**
 * The metadata object's relation answer: every row of {@code pg_class} with its schema and
 * relation kind as a table type, the relation comment and the five empty trailing columns.
 * The statement is assembled under the connection lock from constant fragments chosen by
 * the caller's arguments.
 */
final class DbmdTables {
    private static final String[] EMPTY_NAMES = {
        "TABLE_CAT", "TABLE_SCHEM", "TABLE_NAME", "TABLE_TYPE", "REMARKS", "TYPE_CAT",
        "TYPE_SCHEM", "TYPE_NAME", "SELF_REFERENCING_COL_NAME", "REF_GENERATION",
    };

    private static final int[] EMPTY_TYPE_OIDS = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
    };

    private static final String PRIVILEGES =
            "SELECT, INSERT, UPDATE, DELETE, REFERENCES, TRIGGER";

    private static final String NOT_SYSTEM_SCHEMA =
            "NOT (n.nspname ~ '^pg_' OR n.nspname = 'information_schema')";

    private static final String NOT_SHARED_SCHEMA =
            "NOT (n.nspname = 'pg_catalog' OR n.nspname = 'information_schema')";

    private static final String SYSTEM_SCHEMA =
            "n.nspname ~ '^(pg_catalog|information_schema)$'";

    private static final String TOAST_SCHEMA = "n.nspname ~ '^pg_toast$'";

    private static final String TEMPORARY_SCHEMA = "n.nspname ~ '^pg_temp_'";

    private static final String TABLE_TYPE =
            " CASE"
                    + " WHEN n.nspname ~ '^pg_'"
                    + " OR n.nspname = 'information_schema' THEN CASE"
                    + " WHEN n.nspname = 'pg_catalog'"
                    + " OR n.nspname = 'information_schema' THEN CASE c.relkind"
                    + " WHEN 'r' THEN 'SYSTEM TABLE'"
                    + " WHEN 'v' THEN 'SYSTEM VIEW'"
                    + " WHEN 'i' THEN 'SYSTEM INDEX'"
                    + " ELSE NULL END"
                    + " WHEN n.nspname = 'pg_toast' THEN CASE c.relkind"
                    + " WHEN 'r' THEN 'SYSTEM TOAST TABLE'"
                    + " WHEN 'i' THEN 'SYSTEM TOAST INDEX'"
                    + " ELSE NULL END"
                    + " ELSE CASE c.relkind"
                    + " WHEN 'r' THEN 'TEMPORARY TABLE'"
                    + " WHEN 'p' THEN 'TEMPORARY TABLE'"
                    + " WHEN 'i' THEN 'TEMPORARY INDEX'"
                    + " WHEN 'S' THEN 'TEMPORARY SEQUENCE'"
                    + " WHEN 'v' THEN 'TEMPORARY VIEW'"
                    + " ELSE NULL END END"
                    + " ELSE CASE c.relkind"
                    + " WHEN 'r' THEN 'TABLE'"
                    + " WHEN 'p' THEN 'PARTITIONED TABLE'"
                    + " WHEN 'i' THEN 'INDEX'"
                    + " WHEN 'S' THEN 'SEQUENCE'"
                    + " WHEN 'v' THEN 'VIEW'"
                    + " WHEN 'c' THEN 'TYPE'"
                    + " WHEN 'f' THEN 'FOREIGN TABLE'"
                    + " WHEN 'm' THEN 'MATERIALIZED VIEW'"
                    + " ELSE NULL END END";

    private static final String TABLES_SQL =
            "SELECT pg_catalog.current_database() AS \"TABLE_CAT\","
                    + " n.nspname AS \"TABLE_SCHEM\","
                    + " c.relname AS \"TABLE_NAME\","
                    + TABLE_TYPE + " AS \"TABLE_TYPE\","
                    + " pg_catalog.obj_description(c.oid, 'pg_class') AS \"REMARKS\","
                    + " '' AS \"TYPE_CAT\","
                    + " '' AS \"TYPE_SCHEM\","
                    + " '' AS \"TYPE_NAME\","
                    + " '' AS \"SELF_REFERENCING_COL_NAME\","
                    + " '' AS \"REF_GENERATION\""
                    + " FROM pg_catalog.pg_class AS c"
                    + " JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace"
                    + " WHERE true";

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdTables(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    ResultSet getTables(String catalog, String schemaPattern, String tableNamePattern,
            String[] types) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(EMPTY_NAMES, EMPTY_TYPE_OIDS, List.of());
            }
            List<String> parameters = new ArrayList<>(4);
            StringBuilder sql = new StringBuilder(TABLES_SQL);
            if (schemaPattern != null) {
                sql.append(" AND n.nspname::text LIKE ?");
                parameters.add(schemaPattern);
            }
            if (queries.hideUnprivileged()) {
                sql.append(" AND pg_catalog.has_table_privilege(c.oid, ?)");
                parameters.add(PRIVILEGES);
            }
            if (tableNamePattern != null) {
                sql.append(" AND c.relname::text LIKE ?");
                parameters.add(tableNamePattern);
            }
            if (types != null) {
                sql.append(" AND (false");
                for (String type : types) {
                    String clause = typeClause(type);
                    if (clause != null) {
                        sql.append(" OR ( ").append(clause).append(" )");
                    }
                }
                sql.append(")");
            }
            sql.append(" ORDER BY \"TABLE_TYPE\", \"TABLE_SCHEM\", \"TABLE_NAME\"");
            return queries.query(sql.toString(), parameters.toArray(new String[0]));
        } finally {
            connection.lock.unlock();
        }
    }

    private static String typeClause(String type) {
        if (type == null) {
            return null;
        }
        return switch (type) {
            case "TABLE" -> "c.relkind = 'r' AND " + NOT_SYSTEM_SCHEMA;
            case "PARTITIONED TABLE" -> "c.relkind = 'p' AND " + NOT_SYSTEM_SCHEMA;
            case "VIEW" -> "c.relkind = 'v' AND " + NOT_SHARED_SCHEMA;
            case "INDEX" -> "c.relkind = 'i' AND " + NOT_SYSTEM_SCHEMA;
            case "PARTITIONED INDEX" -> "c.relkind = 'I' AND " + NOT_SYSTEM_SCHEMA;
            case "SEQUENCE" -> "c.relkind = 'S'";
            case "TYPE" -> "c.relkind = 'c' AND " + NOT_SYSTEM_SCHEMA;
            case "SYSTEM TABLE" -> "c.relkind = 'r' AND " + SYSTEM_SCHEMA;
            case "SYSTEM TOAST TABLE" -> "c.relkind = 'r' AND " + TOAST_SCHEMA;
            case "SYSTEM TOAST INDEX" -> "c.relkind = 'i' AND " + TOAST_SCHEMA;
            case "SYSTEM VIEW" -> "c.relkind = 'v' AND " + SYSTEM_SCHEMA;
            case "SYSTEM INDEX" -> "c.relkind = 'i' AND " + SYSTEM_SCHEMA;
            case "TEMPORARY TABLE" -> TEMPORARY_SCHEMA
                    + " AND (c.relkind = 'r' OR c.relkind = 'p')";
            case "TEMPORARY INDEX" -> TEMPORARY_SCHEMA + " AND c.relkind = 'i'";
            case "TEMPORARY VIEW" -> TEMPORARY_SCHEMA + " AND c.relkind = 'v'";
            case "TEMPORARY SEQUENCE" -> TEMPORARY_SCHEMA + " AND c.relkind = 'S'";
            case "FOREIGN TABLE" -> "c.relkind = 'f'";
            case "MATERIALIZED VIEW" -> "c.relkind = 'm'";
            default -> null;
        };
    }
}