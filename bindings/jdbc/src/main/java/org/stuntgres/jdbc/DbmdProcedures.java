package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;

/**
 * The metadata object's procedure answers: one row per procedure the catalog describes, with
 * the schema, name, comment, JDBC procedure type 2 and the {@code name_oid} specific name
 * PostgreSQL records. Functions and aggregates are not listed. The query runs under the
 * connection lock; the foreign and empty catalog answers take the same lock and return the
 * same column shape with no rows.
 */
final class DbmdProcedures {
    private static final String PROCEDURES_SQL =
            "SELECT pg_catalog.current_database() AS \"PROCEDURE_CAT\","
            + " n.nspname AS \"PROCEDURE_SCHEM\","
            + " p.proname AS \"PROCEDURE_NAME\","
            + " CAST(NULL AS text) AS \"?column?\","
            + " CAST(NULL AS text) AS \"?column?\","
            + " CAST(NULL AS text) AS \"?column?\","
            + " d.description AS \"REMARKS\","
            + " CAST(2 AS integer) AS \"PROCEDURE_TYPE\","
            + " CAST(p.proname AS text) || '_' || CAST(p.oid AS text)"
            + " AS \"SPECIFIC_NAME\""
            + " FROM pg_catalog.pg_proc AS p"
            + " JOIN pg_catalog.pg_namespace AS n ON n.oid = p.pronamespace"
            + " LEFT JOIN pg_catalog.pg_description AS d"
            + " ON d.objoid = p.oid"
            + " AND d.classoid = 'pg_catalog.pg_proc'::regclass"
            + " WHERE p.prokind = 'p'";

    private static final String SCHEMA_FILTER = " AND n.nspname::text LIKE ?";
    private static final String NAME_FILTER = " AND p.proname::text LIKE ?";
    private static final String PRIVILEGE_FILTER =
            " AND pg_catalog.has_function_privilege(p.oid, 'EXECUTE')";
    private static final String PROCEDURES_ORDER =
            " ORDER BY \"PROCEDURE_SCHEM\", \"PROCEDURE_NAME\", CAST(p.oid AS text)";

    private static final String[] PROCEDURE_NAMES = {
        "PROCEDURE_CAT", "PROCEDURE_SCHEM", "PROCEDURE_NAME", "", "", "",
        "REMARKS", "PROCEDURE_TYPE", "SPECIFIC_NAME"
    };

    private static final int[] EMPTY_PROCEDURE_OIDS = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR
    };

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdProcedures(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each procedure matching the catalog, schema pattern and procedure
     * name pattern, ordered by schema, name and routine OID. A null schema pattern or name
     * pattern matches every schema or name, and an empty pattern matches no name. When the
     * connection hides unprivileged objects, only procedures the session may execute are
     * listed. The three unnamed columns and the comment are null, the type code is 2
     * (returns a result) and the specific name is the name, an underscore and the OID. A
     * catalog other than the connection's answers with the same columns and no rows.
     *
     * @param catalog a catalog name, or null for the connection's own catalog
     * @param schemaPattern a schema name pattern, or null for every schema
     * @param procedureNamePattern a procedure name pattern, or null for every name
     * @return the rows described by the JDBC getProcedures contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getProcedures(String catalog, String schemaPattern,
            String procedureNamePattern) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(PROCEDURE_NAMES, EMPTY_PROCEDURE_OIDS, List.of());
            }
            StringBuilder sql = new StringBuilder(PROCEDURES_SQL);
            List<String> parameters = new ArrayList<>(2);
            if (schemaPattern != null) {
                sql.append(SCHEMA_FILTER);
                parameters.add(schemaPattern);
            }
            if (procedureNamePattern != null) {
                sql.append(NAME_FILTER);
                parameters.add(procedureNamePattern);
            }
            if (queries.hideUnprivileged()) {
                sql.append(PRIVILEGE_FILTER);
            }
            sql.append(PROCEDURES_ORDER);
            return queries.query(sql.toString(), parameters.toArray(new String[0]));
        } finally {
            connection.lock.unlock();
        }
    }
}