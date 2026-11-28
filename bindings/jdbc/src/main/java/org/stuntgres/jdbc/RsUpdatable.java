package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Analysis of an updatable result set: its table, its key columns and the base column of
 * every result column. The analysis runs once, on the first update method.
 */
abstract class RsUpdatable extends RsRefCursor {
    private static final String RELATION = """
            SELECT n.nspname, c.relname, a.attnum, a.attname, a.attnotnull
              FROM pg_catalog.pg_class c
              JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
              JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid
             WHERE c.oid = $1 AND a.attnum > 0 AND NOT a.attisdropped
             ORDER BY a.attnum
            """;
    private static final String KEY_INDEXES = """
            SELECT i.indisprimary, i.indnkeyatts, i.indkey
              FROM pg_catalog.pg_index i
             WHERE i.indrelid = $1 AND i.indisunique
               AND i.indpred IS NULL AND i.indexprs IS NULL
             ORDER BY i.indisprimary DESC, i.indexrelid
            """;
    private static final String NOT_ONE_TABLE =
            "ResultSet is not updateable. The query that generated this result set must select "
            + "only one table, and must select all primary keys from that table.";

    // Published by the first successful analysis only; a failure leaves analysed false.
    long tableOid; // the relation OID as an unsigned 32-bit value
    String tableName; // schema-qualified, both parts quoted
    int[] keyColumns; // 1-based result column indexes, in index key order
    String[] baseColumnNames; // per result column; null for an expression column
    boolean analysed;

    RsUpdatable(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    // The caller holds connection.lock and has checked that the result set is open.
    @Override
    void checkUpdateable() throws SQLException {
        if (concurrency == ResultSet.CONCUR_READ_ONLY) {
            super.checkUpdateable();
            return;
        }
        if (!analysed) {
            analyse();
        }
    }

    // The caller holds connection.lock. The fields are published only after both lookups and
    // the key choice succeed, so a later call retries an analysis that failed.
    private void analyse() throws SQLException {
        int origin = singleOrigin();
        String oid = Integer.toUnsignedString(origin);
        PqResult relation = connection.queryOwn(RELATION, oid);
        int attributeCount = relation.rowCount();
        int[] attributes = new int[attributeCount];
        String[] attributeNames = new String[attributeCount];
        boolean[] notNull = new boolean[attributeCount];
        for (int row = 0; row < attributeCount; row++) {
            attributes[row] = Integer.parseInt(relation.string(row, 2));
            attributeNames[row] = relation.string(row, 3);
            notNull[row] = "t".equals(relation.string(row, 4));
        }
        // An absent relation row is the only case without a name; the OID then identifies it.
        String name = attributeCount == 0
                ? oid
                : connection.escapeIdentifier(relation.string(0, 0)) + "."
                        + connection.escapeIdentifier(relation.string(0, 1));
        int[] baseAttnums = baseAttributes(origin);
        String[] baseNames = baseNames(baseAttnums, attributes, attributeNames);
        PqResult indexes = connection.queryOwn(KEY_INDEXES, oid);
        int[] key = null;
        for (int row = 0; row < indexes.rowCount() && key == null; row++) {
            int[] candidates = keyAttributes(indexes.string(row, 1), indexes.string(row, 2));
            if (candidates != null && covered(candidates, baseAttnums, attributes, notNull)) {
                key = keyPositions(candidates, baseAttnums);
            }
        }
        if (key == null) {
            throw new PSQLException(
                    "No eligible primary or unique key found for table " + name + ".",
                    PSQLState.INVALID_CURSOR_STATE);
        }
        tableOid = Integer.toUnsignedLong(origin);
        tableName = name;
        keyColumns = key;
        baseColumnNames = baseNames;
        analysed = true;
    }

    // The one table the result selects from; no origin and mixed origins are both rejected.
    private int singleOrigin() throws SQLException {
        int origin = 0;
        for (int column = 0; column < data.columnCount(); column++) {
            int oid = data.tableOid(column);
            if (oid == 0) {
                continue;
            }
            if (origin != 0 && origin != oid) {
                throw new PSQLException(NOT_ONE_TABLE, PSQLState.INVALID_CURSOR_STATE);
            }
            origin = oid;
        }
        if (origin == 0) {
            throw new PSQLException(NOT_ONE_TABLE, PSQLState.INVALID_CURSOR_STATE);
        }
        return origin;
    }

    // Per result column, the attribute number of the origin table; zero for anything else.
    private int[] baseAttributes(int origin) {
        int[] baseAttnums = new int[data.columnCount()];
        for (int column = 0; column < baseAttnums.length; column++) {
            baseAttnums[column] = data.tableOid(column) == origin ? data.tableColumn(column) : 0;
        }
        return baseAttnums;
    }

    private static String[] baseNames(int[] baseAttnums, int[] attributes, String[] names) {
        String[] baseNames = new String[baseAttnums.length];
        for (int column = 0; column < baseAttnums.length; column++) {
            int row = indexOf(attributes, baseAttnums[column]);
            baseNames[column] = row < 0 ? null : names[row];
        }
        return baseNames;
    }

    // The key attributes of one index: the first indnkeyatts entries of its indkey vector.
    private static int[] keyAttributes(String keyCountText, String vector) {
        if (keyCountText == null || vector == null) {
            return null;
        }
        int keyCount = Integer.parseInt(keyCountText);
        if (keyCount <= 0 || vector.isBlank()) {
            return null;
        }
        String[] parts = vector.trim().split("\\s+");
        if (parts.length < keyCount) {
            return null;
        }
        int[] keyAttnums = new int[keyCount];
        for (int i = 0; i < keyCount; i++) {
            keyAttnums[i] = Integer.parseInt(parts[i]);
        }
        return keyAttnums;
    }

    // Every key attribute exists, is NOT NULL and occurs in the result.
    private static boolean covered(int[] keyAttnums, int[] baseAttnums, int[] attributes,
            boolean[] notNull) {
        for (int keyAttnum : keyAttnums) {
            int row = indexOf(attributes, keyAttnum);
            if (row < 0 || !notNull[row] || indexOf(baseAttnums, keyAttnum) < 0) {
                return false;
            }
        }
        return true;
    }

    // The result column index, one-based, of each key attribute in index key order.
    private static int[] keyPositions(int[] keyAttnums, int[] baseAttnums) {
        int[] positions = new int[keyAttnums.length];
        for (int i = 0; i < keyAttnums.length; i++) {
            positions[i] = indexOf(baseAttnums, keyAttnums[i]) + 1;
        }
        return positions;
    }

    private static int indexOf(int[] values, int value) {
        for (int i = 0; i < values.length; i++) {
            if (values[i] == value) {
                return i;
            }
        }
        return -1;
    }
}