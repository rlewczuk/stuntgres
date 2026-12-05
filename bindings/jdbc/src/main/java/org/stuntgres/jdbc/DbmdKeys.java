package org.stuntgres.jdbc;

import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeTable;

/**
 * The metadata object's primary-key, best-row and version-column answers: one row per key
 * column from {@code pg_constraint}, the primary index's columns with their type sizes,
 * and PostgreSQL's fixed {@code ctid} version column. Every statement runs under the
 * connection lock; results that no statement supplies are built in memory.
 */
final class DbmdKeys {
    private static final String PRIMARY_KEYS_SQL =
            "SELECT pg_catalog.current_database() AS \"TABLE_CAT\","
                    + " n.nspname AS \"TABLE_SCHEM\","
                    + " ct.relname AS \"TABLE_NAME\","
                    + " a.attname AS \"COLUMN_NAME\","
                    + " CAST(k.ord AS integer) AS \"KEY_SEQ\","
                    + " con.conname AS \"PK_NAME\""
                    + " FROM pg_catalog.pg_constraint AS con"
                    + " JOIN pg_catalog.pg_class AS ct ON ct.oid = con.conrelid"
                    + " JOIN pg_catalog.pg_namespace AS n ON n.oid = ct.relnamespace"
                    + " JOIN LATERAL pg_catalog.unnest(con.conkey) WITH ORDINALITY"
                    + " AS k(attnum, ord) ON true"
                    + " JOIN pg_catalog.pg_attribute AS a"
                    + " ON a.attrelid = ct.oid AND a.attnum = k.attnum"
                    + " WHERE con.contype = 'p'";

    private static final String PRIMARY_KEYS_SCHEMA = " AND n.nspname = ?";
    private static final String PRIMARY_KEYS_TABLE = " AND ct.relname = ?";
    private static final String PRIMARY_KEYS_ORDER =
            " ORDER BY ct.relname, con.conname, k.ord, n.nspname";

    private static final String BEST_ROW_SQL =
            "SELECT a.attname, a.atttypid, a.atttypmod"
                    + " FROM pg_catalog.pg_index AS i"
                    + " JOIN pg_catalog.pg_class AS ct ON ct.oid = i.indrelid"
                    + " JOIN pg_catalog.pg_namespace AS n ON n.oid = ct.relnamespace"
                    + " JOIN LATERAL pg_catalog.generate_series(0, i.indnatts - 1)"
                    + " AS s(pos) ON true"
                    + " JOIN pg_catalog.pg_attribute AS a"
                    + " ON a.attrelid = ct.oid AND a.attnum = i.indkey[s.pos]"
                    + " WHERE i.indisprimary";

    private static final String BEST_ROW_SCHEMA = " AND n.nspname = ?";
    private static final String BEST_ROW_TABLE = " AND ct.relname = ?";
    private static final String BEST_ROW_ORDER = " ORDER BY a.attnum";

    private static final String[] KEY_NAMES = {
        "TABLE_CAT", "TABLE_SCHEM", "TABLE_NAME", "COLUMN_NAME", "KEY_SEQ", "PK_NAME"};
    private static final int[] KEY_OIDS = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.INT4, Oid.VARCHAR};
    private static final String[] ROW_NAMES = {
        "SCOPE", "COLUMN_NAME", "DATA_TYPE", "TYPE_NAME", "COLUMN_SIZE", "BUFFER_LENGTH",
        "DECIMAL_DIGITS", "PSEUDO_COLUMN"};
    private static final int[] ROW_OIDS = {
        Oid.INT2, Oid.VARCHAR, Oid.INT2, Oid.VARCHAR, Oid.INT4, Oid.INT4, Oid.INT2,
        Oid.INT2};

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdKeys(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    ResultSet getPrimaryKeys(String catalog, String schema, String table)
            throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(KEY_NAMES, KEY_OIDS, List.of());
            }
            StringBuilder sql = new StringBuilder(PRIMARY_KEYS_SQL);
            List<String> parameters = new ArrayList<>(2);
            if (schema != null) {
                sql.append(PRIMARY_KEYS_SCHEMA);
                parameters.add(schema);
            }
            if (table != null) {
                sql.append(PRIMARY_KEYS_TABLE);
                parameters.add(table);
            }
            sql.append(PRIMARY_KEYS_ORDER);
            return queries.query(sql.toString(), parameters.toArray(new String[0]));
        } finally {
            connection.lock.unlock();
        }
    }

    ResultSet getBestRowIdentifier(String catalog, String schema, String table,
            int scope, boolean nullable) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(ROW_NAMES, ROW_OIDS, List.of());
            }
            StringBuilder sql = new StringBuilder(BEST_ROW_SQL);
            List<String> parameters = new ArrayList<>(2);
            if (schema != null) {
                sql.append(BEST_ROW_SCHEMA);
                parameters.add(schema);
            }
            sql.append(BEST_ROW_TABLE);
            parameters.add(table);
            sql.append(BEST_ROW_ORDER);
            List<String[]> rows = new ArrayList<>();
            try (ResultSet key = queries.query(sql.toString(), parameters.toArray(new String[0]))) {
                while (key.next()) {
                    rows.add(bestRowRow(scope, key));
                }
            }
            return queries.memory(ROW_NAMES, ROW_OIDS, rows);
        } finally {
            connection.lock.unlock();
        }
    }

    ResultSet getVersionColumns(String catalog, String schema, String table)
            throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(ROW_NAMES, ROW_OIDS, List.of());
            }
            PgType tid = TypeTable.byOid(Oid.TID);
            List<String[]> rows = new ArrayList<>(1);
            rows.add(new String[] {
                null,
                "ctid",
                Integer.toString(tid.sqlType()),
                tid.name(),
                null,
                null,
                null,
                Integer.toString(DatabaseMetaData.versionColumnPseudo),
            });
            return queries.memory(ROW_NAMES, ROW_OIDS, rows);
        } finally {
            connection.lock.unlock();
        }
    }

    private String[] bestRowRow(int scope, ResultSet key) throws SQLException {
        int typeOid = (int) key.getLong(2);
        int typeMod = key.getInt(3);
        PgType type = TypeTable.find(typeOid, connection.typeLookup());
        int sqlType = type == null ? Types.OTHER : type.sqlType();
        String typeName = type == null ? "unknown" : type.name();
        int columnSize = TypeTable.precision(typeOid, typeMod);
        if (sqlType != Types.NUMERIC && columnSize == 0) {
            columnSize = TypeTable.displaySize(typeOid, typeMod);
        }
        return new String[] {
            Integer.toString(scope),
            key.getString(1),
            Integer.toString(sqlType),
            typeName,
            Integer.toString(columnSize),
            null,
            Integer.toString(TypeTable.scale(typeOid, typeMod)),
            Integer.toString(DatabaseMetaData.bestRowNotPseudo),
        };
    }
}