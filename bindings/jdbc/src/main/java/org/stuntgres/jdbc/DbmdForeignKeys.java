package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;

/**
 * The metadata object's foreign-key answers: the keys importing into a table, the keys
 * exported by a table and the keys between one primary and one foreign table, with the
 * referenced and referencing column names, the action and deferrability codes and both
 * index names. The query runs under the connection lock; a catalog other than the
 * connection's answers with the same columns and no rows.
 */
final class DbmdForeignKeys {
    // Multi-array unnest must stay unqualified: the server rewrites only that name.
    private static final String FOREIGN_KEYS_SQL =
            "SELECT pg_catalog.current_database() AS \"PKTABLE_CAT\","
                    + " pkn.nspname AS \"PKTABLE_SCHEM\","
                    + " pkc.relname AS \"PKTABLE_NAME\","
                    + " pka.attname AS \"PKCOLUMN_NAME\","
                    + " pg_catalog.current_database() AS \"FKTABLE_CAT\","
                    + " fkn.nspname AS \"FKTABLE_SCHEM\","
                    + " fkc.relname AS \"FKTABLE_NAME\","
                    + " fka.attname AS \"FKCOLUMN_NAME\","
                    + " CAST(k.seq AS integer) AS \"KEY_SEQ\","
                    + " CAST(CASE con.confupdtype"
                    + " WHEN 'c' THEN 0 WHEN 'r' THEN 1 WHEN 'n' THEN 2"
                    + " WHEN 'a' THEN 3 WHEN 'd' THEN 4 END AS integer) AS \"UPDATE_RULE\","
                    + " CAST(CASE con.confdeltype"
                    + " WHEN 'c' THEN 0 WHEN 'r' THEN 1 WHEN 'n' THEN 2"
                    + " WHEN 'a' THEN 3 WHEN 'd' THEN 4 END AS integer) AS \"DELETE_RULE\","
                    + " con.conname AS \"FK_NAME\","
                    + " pkic.relname AS \"PK_NAME\","
                    + " CAST(CASE WHEN con.condeferrable AND con.condeferred THEN 5"
                    + " WHEN con.condeferrable THEN 6 ELSE 7 END AS integer)"
                    + " AS \"DEFERRABILITY\""
                    + " FROM pg_catalog.pg_constraint AS con"
                    + " JOIN pg_catalog.pg_class AS pkc ON pkc.oid = con.confrelid"
                    + " JOIN pg_catalog.pg_namespace AS pkn ON pkn.oid = pkc.relnamespace"
                    + " JOIN pg_catalog.pg_class AS fkc ON fkc.oid = con.conrelid"
                    + " JOIN pg_catalog.pg_namespace AS fkn ON fkn.oid = fkc.relnamespace"
                    + " JOIN pg_catalog.pg_class AS pkic ON pkic.oid = con.conindid"
                    + " CROSS JOIN LATERAL unnest(con.confkey, con.conkey)"
                    + " WITH ORDINALITY AS k(pk_attnum, fk_attnum, seq)"
                    + " JOIN pg_catalog.pg_attribute AS pka"
                    + " ON pka.attrelid = con.confrelid AND pka.attnum = k.pk_attnum"
                    + " JOIN pg_catalog.pg_attribute AS fka"
                    + " ON fka.attrelid = con.conrelid AND fka.attnum = k.fk_attnum"
                    + " WHERE con.contype = 'f'";

    private static final String PRIMARY_SCHEMA_FILTER = " AND pkn.nspname::text = ?";
    private static final String FOREIGN_SCHEMA_FILTER = " AND fkn.nspname::text = ?";
    private static final String PRIMARY_TABLE_FILTER = " AND pkc.relname::text = ?";
    private static final String FOREIGN_TABLE_FILTER = " AND fkc.relname::text = ?";
    private static final String PRIMARY_ORDER =
            " ORDER BY pkn.nspname, pkc.relname, con.conname, k.seq";
    private static final String FOREIGN_ORDER =
            " ORDER BY fkn.nspname, fkc.relname, con.conname, k.seq";

    private static final String[] FOREIGN_KEY_NAMES = {
        "PKTABLE_CAT", "PKTABLE_SCHEM", "PKTABLE_NAME", "PKCOLUMN_NAME",
        "FKTABLE_CAT", "FKTABLE_SCHEM", "FKTABLE_NAME", "FKCOLUMN_NAME",
        "KEY_SEQ", "UPDATE_RULE", "DELETE_RULE", "FK_NAME", "PK_NAME", "DEFERRABILITY"
    };

    private static final int[] EMPTY_FOREIGN_KEY_OIDS = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.INT2, Oid.INT2, Oid.INT2, Oid.VARCHAR, Oid.VARCHAR, Oid.INT2
    };

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdForeignKeys(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    ResultSet getImportedKeys(String catalog, String schema, String table)
            throws SQLException {
        return foreignKeys(null, null, null, catalog, schema, table);
    }

    ResultSet getExportedKeys(String catalog, String schema, String table)
            throws SQLException {
        return foreignKeys(catalog, schema, table, null, null, null);
    }

    ResultSet getCrossReference(String primaryCatalog, String primarySchema,
            String primaryTable, String foreignCatalog, String foreignSchema,
            String foreignTable) throws SQLException {
        return foreignKeys(primaryCatalog, primarySchema, primaryTable, foreignCatalog,
                foreignSchema, foreignTable);
    }

    /**
     * Answers the three foreign-key calls from one statement: the primary-side arguments
     * restrict the referenced table and the foreign-side arguments the referencing table,
     * and only the arguments that are not null add a bound filter. The order groups the
     * rows by the primary side when no primary table is restricted and by the foreign
     * side otherwise, as pgjdbc does.
     *
     * @param primaryCatalog the referenced table's catalog, or null for any
     * @param primarySchema the referenced table's schema, or null for any
     * @param primaryTable the referenced table, or null for any
     * @param foreignCatalog the referencing table's catalog, or null for any
     * @param foreignSchema the referencing table's schema, or null for any
     * @param foreignTable the referencing table, or null for any
     * @return the rows described by the JDBC foreign-key contracts
     * @throws SQLException when the connection is closed or the query fails
     */
    private ResultSet foreignKeys(String primaryCatalog, String primarySchema,
            String primaryTable, String foreignCatalog, String foreignSchema,
            String foreignTable) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(primaryCatalog) || queries.otherCatalog(foreignCatalog)) {
                return queries.memory(FOREIGN_KEY_NAMES, EMPTY_FOREIGN_KEY_OIDS, List.of());
            }
            StringBuilder sql = new StringBuilder(FOREIGN_KEYS_SQL);
            List<String> parameters = new ArrayList<>(4);
            if (primarySchema != null) {
                sql.append(PRIMARY_SCHEMA_FILTER);
                parameters.add(primarySchema);
            }
            if (foreignSchema != null) {
                sql.append(FOREIGN_SCHEMA_FILTER);
                parameters.add(foreignSchema);
            }
            if (primaryTable != null) {
                sql.append(PRIMARY_TABLE_FILTER);
                parameters.add(primaryTable);
            }
            if (foreignTable != null) {
                sql.append(FOREIGN_TABLE_FILTER);
                parameters.add(foreignTable);
            }
            sql.append(primaryTable == null ? PRIMARY_ORDER : FOREIGN_ORDER);
            return queries.query(sql.toString(), parameters.toArray(new String[0]));
        } finally {
            connection.lock.unlock();
        }
    }
}