package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;

/**
 * The metadata object's index answers: one row per column of every index on the named table,
 * with the uniqueness, access method, position, sort direction, predicate and comment facts
 * PostgreSQL records. There is no statistic row. The query runs under the connection lock;
 * the foreign and empty catalog answers take the same lock and return the same column shape
 * with no rows.
 */
final class DbmdIndexes {
    private static final String INDEXES_SQL =
            "SELECT pg_catalog.current_database() AS \"TABLE_CAT\","
            + " n.nspname AS \"TABLE_SCHEM\","
            + " ct.relname AS \"TABLE_NAME\","
            + " NOT i.indisunique AS \"NON_UNIQUE\","
            + " CAST(NULL AS text) AS \"INDEX_QUALIFIER\","
            + " ci.relname AS \"INDEX_NAME\","
            + " CASE WHEN i.indisclustered THEN 1"
            + " WHEN am.amname = 'hash' THEN 2 ELSE 3 END AS \"TYPE\","
            + " s.pos + 1 AS \"ORDINAL_POSITION\","
            + " trim(both '\"' from pg_catalog.pg_get_indexdef(ci.oid, s.pos + 1, false))"
            + " AS \"COLUMN_NAME\","
            + " CASE WHEN am.amname = 'btree' THEN"
            + " CASE WHEN (i.indoption[s.pos] & 1) = 1 THEN 'D' ELSE 'A' END"
            + " END AS \"ASC_OR_DESC\","
            + " ci.reltuples AS \"CARDINALITY\","
            + " ci.relpages AS \"PAGES\","
            + " pg_catalog.pg_get_expr(i.indpred, i.indrelid) AS \"FILTER_CONDITION\","
            + " d.description AS \"REMARKS\""
            + " FROM pg_catalog.pg_class AS ct"
            + " JOIN pg_catalog.pg_namespace AS n ON n.oid = ct.relnamespace"
            + " JOIN pg_catalog.pg_index AS i ON i.indrelid = ct.oid"
            + " JOIN pg_catalog.pg_class AS ci ON ci.oid = i.indexrelid"
            + " JOIN pg_catalog.pg_am AS am ON am.oid = ci.relam"
            + " JOIN LATERAL pg_catalog.generate_series(0, i.indnatts - 1) AS s(pos) ON true"
            + " LEFT JOIN pg_catalog.pg_description AS d"
            + " ON d.objoid = ci.oid"
            + " AND d.classoid = 'pg_catalog.pg_class'::regclass"
            + " WHERE ct.relname = ?";

    private static final String SCHEMA_FILTER = " AND n.nspname = ?";
    private static final String UNIQUE_FILTER = " AND i.indisunique";
    private static final String INDEXES_ORDER =
            " ORDER BY \"NON_UNIQUE\", \"TYPE\", \"INDEX_NAME\", \"ORDINAL_POSITION\"";

    private static final String[] INDEX_COLUMNS = {
        "TABLE_CAT", "TABLE_SCHEM", "TABLE_NAME", "NON_UNIQUE", "INDEX_QUALIFIER",
        "INDEX_NAME", "TYPE", "ORDINAL_POSITION", "COLUMN_NAME", "ASC_OR_DESC",
        "CARDINALITY", "PAGES", "FILTER_CONDITION", "REMARKS"
    };

    private static final int[] INDEX_TYPES = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.INT4, Oid.BOOL, Oid.VARCHAR,
        Oid.VARCHAR, Oid.INT2, Oid.INT2, Oid.VARCHAR, Oid.VARCHAR,
        Oid.INT8, Oid.INT8, Oid.VARCHAR, Oid.VARCHAR
    };

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdIndexes(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each column of each index on the named table, ordered by
     * uniqueness, type, index name and position. The table name is compared exactly and a
     * null name matches nothing; a null schema matches every schema. When {@code unique} is
     * true only unique indexes are listed, and {@code approximate} has no effect. A catalog
     * other than the connection's answers with the same columns and no rows.
     *
     * @param catalog a catalog name, or null for the connection's own catalog
     * @param schema a schema name, or null for every schema
     * @param tableName a table name, or null for no table
     * @param unique whether only unique indexes are listed
     * @param approximate whether the statistics may be approximate; ignored
     * @return the rows described by the JDBC getIndexInfo contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getIndexInfo(String catalog, String schema, String tableName,
            boolean unique, boolean approximate) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(INDEX_COLUMNS, INDEX_TYPES, List.of());
            }
            StringBuilder sql = new StringBuilder(INDEXES_SQL);
            List<String> parameters = new ArrayList<>(2);
            parameters.add(tableName);
            if (schema != null) {
                sql.append(SCHEMA_FILTER);
                parameters.add(schema);
            }
            if (unique) {
                sql.append(UNIQUE_FILTER);
            }
            sql.append(INDEXES_ORDER);
            return queries.query(sql.toString(), parameters.toArray(new String[0]));
        } finally {
            connection.lock.unlock();
        }
    }
}