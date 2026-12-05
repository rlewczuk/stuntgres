package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;

/**
 * The metadata object's function answers: one row per function that the patterns select, with
 * the comment, result kind and specific-name facts PostgreSQL records. Procedures and
 * aggregates are not rows. The query runs under the connection lock; the foreign and empty
 * catalog answers take the same lock and return the reference's seven-position column shape
 * with no rows.
 */
final class DbmdFunctions {
    private static final String FUNCTIONS_SQL =
            "SELECT pg_catalog.current_database() AS \"FUNCTION_CAT\","
                    + " n.nspname AS \"FUNCTION_SCHEM\","
                    + " p.proname AS \"FUNCTION_NAME\","
                    + " pg_catalog.obj_description(p.oid, 'pg_proc') AS \"REMARKS\","
                    + " CASE WHEN p.proretset THEN 2 ELSE 1 END AS \"FUNCTION_TYPE\","
                    + " p.proname::text || '_' || p.oid::text AS \"SPECIFIC_NAME\""
                    + " FROM pg_catalog.pg_proc AS p"
                    + " JOIN pg_catalog.pg_namespace AS n ON n.oid = p.pronamespace"
                    + " WHERE p.prokind = 'f'";

    private static final String SCHEMA_FILTER = " AND n.nspname::text LIKE ?";
    private static final String NAME_FILTER = " AND p.proname::text LIKE ?";
    private static final String PRIVILEGE_FILTER =
            " AND pg_catalog.has_function_privilege(p.oid, 'EXECUTE')";
    private static final String FUNCTIONS_ORDER =
            " ORDER BY \"FUNCTION_SCHEM\", \"FUNCTION_NAME\", p.oid::text";

    private static final String[] EMPTY_COLUMNS = {
        "FUNCTION_CAT", "FUNCTION_SCHEM", "FUNCTION_NAME", "", "FUNCTION_TYPE", "REMARKS",
        "SPECIFIC_NAME"
    };

    private static final int[] EMPTY_TYPES = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.INT2, Oid.VARCHAR,
        Oid.VARCHAR
    };

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdFunctions(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each function of {@code prokind} {@code f} that the patterns
     * select, ordered by schema, name and OID. A null schema pattern matches every schema; a
     * null name pattern matches every function name, while the empty pattern matches none.
     * When {@code hideUnprivilegedObjects} is set only functions the session may execute are
     * listed. A catalog other than the connection's answers with the reference's seven
     * columns and no rows.
     *
     * @param catalog a catalog name, or null for the connection's own catalog
     * @param schemaPattern a schema name pattern, or null for every schema
     * @param functionNamePattern a function name pattern, or null for every function
     * @return the rows described by the JDBC getFunctions contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getFunctions(String catalog, String schemaPattern,
            String functionNamePattern) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(EMPTY_COLUMNS, EMPTY_TYPES, List.of());
            }
            StringBuilder sql = new StringBuilder(FUNCTIONS_SQL);
            List<String> parameters = new ArrayList<>(2);
            if (schemaPattern != null) {
                sql.append(SCHEMA_FILTER);
                parameters.add(schemaPattern);
            }
            if (functionNamePattern != null) {
                sql.append(NAME_FILTER);
                parameters.add(functionNamePattern);
            }
            if (queries.hideUnprivileged()) {
                sql.append(PRIVILEGE_FILTER);
            }
            sql.append(FUNCTIONS_ORDER);
            return queries.query(sql.toString(), parameters.toArray(new String[0]));
        } finally {
            connection.lock.unlock();
        }
    }
}