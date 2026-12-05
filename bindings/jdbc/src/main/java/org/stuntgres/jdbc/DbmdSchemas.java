package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;

/**
 * The metadata object's schema, catalog and table-type answers: the namespaces visible to
 * the session, the databases that accept connections and the fixed set of table types.
 * Every statement runs under the connection lock.
 */
final class DbmdSchemas {
    private static final String SCHEMAS_SQL =
            "SELECT n.nspname AS \"TABLE_SCHEM\","
                    + " pg_catalog.current_database() AS \"TABLE_CATALOG\""
                    + " FROM pg_catalog.pg_namespace AS n"
                    + " WHERE n.nspname::text <> ?"
                    + " AND (n.nspname::text NOT LIKE ?"
                    + " OR n.nspname = (pg_catalog.current_schemas(true))[1])"
                    + " AND (n.nspname::text NOT LIKE ?"
                    + " OR n.nspname::text = pg_catalog.replace("
                    + "((pg_catalog.current_schemas(true))[1])::text, ?, ?))";

    private static final String CATALOGS_SQL =
            "SELECT d.datname AS \"TABLE_CAT\""
                    + " FROM pg_catalog.pg_database AS d"
                    + " WHERE d.datallowconn = true"
                    + " ORDER BY d.datname";

    static final String[] TABLE_TYPES = {
        "FOREIGN TABLE", "INDEX", "MATERIALIZED VIEW", "PARTITIONED INDEX",
        "PARTITIONED TABLE", "SEQUENCE", "SYSTEM INDEX", "SYSTEM TABLE",
        "SYSTEM TOAST INDEX", "SYSTEM TOAST TABLE", "SYSTEM VIEW", "TABLE",
        "TEMPORARY INDEX", "TEMPORARY SEQUENCE", "TEMPORARY TABLE", "TEMPORARY VIEW",
        "TYPE", "VIEW",
    };

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdSchemas(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    ResultSet getSchemas() throws SQLException {
        return getSchemas(null, null);
    }

    ResultSet getSchemas(String catalog, String schemaPattern) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(new String[] {"TABLE_CAT", "TABLE_SCHEM"},
                        new int[] {Oid.VARCHAR, Oid.VARCHAR}, List.of());
            }
            List<String> parameters = new ArrayList<>(6);
            parameters.add("pg_toast");
            parameters.add("pg\\_temp\\_%");
            parameters.add("pg\\_toast\\_temp\\_%");
            parameters.add("pg_temp_");
            parameters.add("pg_toast_temp_");
            StringBuilder sql = new StringBuilder(SCHEMAS_SQL);
            if (schemaPattern != null) {
                sql.append(" AND n.nspname::text LIKE ?");
                parameters.add(schemaPattern);
            }
            if (queries.hideUnprivileged()) {
                sql.append(" AND pg_catalog.has_schema_privilege(n.nspname::text, ?)");
                parameters.add("USAGE, CREATE");
            }
            sql.append(" ORDER BY n.nspname");
            return queries.query(sql.toString(), parameters.toArray(new String[0]));
        } finally {
            connection.lock.unlock();
        }
    }

    ResultSet getCatalogs() throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            return queries.query(CATALOGS_SQL);
        } finally {
            connection.lock.unlock();
        }
    }

    ResultSet getTableTypes() throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            List<String[]> rows = new ArrayList<>(TABLE_TYPES.length);
            for (String type : TABLE_TYPES) {
                rows.add(new String[] {type});
            }
            return queries.memory(new String[] {"TABLE_TYPE"}, new int[] {Oid.VARCHAR}, rows);
        } finally {
            connection.lock.unlock();
        }
    }
}