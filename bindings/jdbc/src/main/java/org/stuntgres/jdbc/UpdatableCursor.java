package org.stuntgres.jdbc;

import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.Reader;
import java.nio.charset.StandardCharsets;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.Map;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Updatable cursor state and row operations for an updatable result set: lazy table/key
 * analysis, pending cell updates, insert-row cursor state, and SQL row mutations
 * ({@code updateRow}, {@code deleteRow}, {@code refreshRow}, {@code insertRow}). All
 * methods assume the caller holds {@code owner.connection.lock} and has checked that
 * {@code owner} is open.
 */
final class UpdatableCursor {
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
    private static final String READ_ONLY =
            "A ResultSet with concurrency CONCUR_READ_ONLY cannot be updated.";
    private static final String NOT_ONE_TABLE =
            "ResultSet is not updateable. The query that generated this result set must select "
            + "only one table, and must select all primary keys from that table.";
    private static final String ROW_REQUIRED = "Cannot update the ResultSet because it is "
            + "either before the start or after the end of the results.";
    private static final String CANCEL_ON_INSERT_ROW =
            "Cannot call cancelRowUpdates() when on the insert row.";
    private static final String EXPRESSION_COLUMN = "An expression column cannot be updated.";
    private static final String READER_FAILED = "The reader could not be read.";
    private static final String STREAM_FAILED = "The stream could not be read.";
    private static final String UPDATE_ON_INSERT_ROW =
            "updateRow cannot be called on the insert row.";
    private static final String UPDATE_OFF_ROW =
            "updateRow requires the cursor to be on a row.";
    private static final String DELETE_ON_INSERT_ROW =
            "Cannot call deleteRow() when on the insert row.";
    private static final String DELETE_OFF_ROW =
            "deleteRow requires the cursor to be on a row.";
    private static final String REFRESH_ON_INSERT_ROW = "Can't refresh the insert row.";
    private static final String NOT_ON_INSERT_ROW = "Not on the insert row.";
    private static final String NO_VALUES =
            "You must specify at least one column value to insert a row.";

    private final RsObjectGetters owner;

    // Published by the first successful analysis only; a failure leaves analysed false.
    private String tableName; // schema-qualified, both parts quoted
    private int[] keyColumns; // 1-based result column indexes, in index key order
    private String[] baseColumnNames; // per result column; null for an expression column
    private boolean analysed;

    /** Pending values by one-based result column index; a null value is SQL NULL. */
    private final Map<Integer, Object> pending = new LinkedHashMap<>();
    /** True while the cursor is on the insert row. */
    boolean onInsertRow;
    /**
     * True when the last recorded update targeted a current row rather than the insert
     * row. Pending values may still be present while it is false, both on the insert row
     * and after leaving it.
     */
    private boolean doingUpdates;

    UpdatableCursor(RsObjectGetters owner) {
        this.owner = owner;
    }

    void checkUpdateable() throws SQLException {
        if (owner.concurrency == ResultSet.CONCUR_READ_ONLY) {
            throw new PSQLException(READ_ONLY, PSQLState.INVALID_CURSOR_STATE);
        }
        if (!analysed) {
            analyse();
        }
    }

    void updateValue(int columnIndex, Object value) throws SQLException {
        checkUpdateable();
        if (!onInsertRow && (owner.row < 0 || owner.row >= owner.rowCount)) {
            throw new PSQLException(ROW_REQUIRED, PSQLState.INVALID_CURSOR_STATE);
        }
        if (columnIndex < 1 || columnIndex > owner.data.columnCount()) {
            throw Errors.columnIndex(columnIndex, owner.data.columnCount());
        }
        if (baseColumnNames[columnIndex - 1] == null) {
            throw new PSQLException(EXPRESSION_COLUMN, PSQLState.INVALID_CURSOR_STATE);
        }
        doingUpdates = !onInsertRow;
        pending.put(columnIndex, value);
    }

    void updateAsciiStream(int columnIndex, InputStream stream, int length) throws SQLException {
        checkUpdateable();
        if (stream == null) {
            updateValue(columnIndex, null);
            return;
        }
        if (length < 0) {
            throw Errors.invalidValue("length", length);
        }
        updateValue(columnIndex,
                readText(new InputStreamReader(stream, StandardCharsets.US_ASCII), length));
    }

    void updateBinaryStream(int columnIndex, InputStream stream, int length) throws SQLException {
        checkUpdateable();
        if (stream == null) {
            updateValue(columnIndex, null);
            return;
        }
        if (length < 0) {
            throw Errors.invalidValue("length", length);
        }
        updateValue(columnIndex, readBytes(stream, length));
    }

    void updateCharacterStream(int columnIndex, Reader reader, int length) throws SQLException {
        checkUpdateable();
        if (reader == null) {
            updateValue(columnIndex, null);
            return;
        }
        if (length < 0) {
            throw Errors.invalidValue("length", length);
        }
        updateValue(columnIndex, readText(reader, length));
    }

    void moveToInsertRow() throws SQLException {
        checkUpdateable();
        pending.clear();
        onInsertRow = true;
        doingUpdates = false;
    }

    void moveToCurrentRow() throws SQLException {
        checkUpdateable();
        pending.clear();
        onInsertRow = false;
        doingUpdates = false;
    }

    void cancelRowUpdates() throws SQLException {
        if (onInsertRow) {
            throw new PSQLException(CANCEL_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
        }
        if (owner.concurrency == ResultSet.CONCUR_READ_ONLY
                && owner.row >= 0 && owner.row < owner.rowCount) {
            return;
        }
        checkUpdateable();
        pending.clear();
        doingUpdates = false;
    }

    void updateRow() throws SQLException {
        checkUpdateable();
        if (onInsertRow) {
            throw new PSQLException(UPDATE_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
        }
        if (owner.row < 0 || owner.row >= owner.rowCount) {
            throw new PSQLException(UPDATE_OFF_ROW, PSQLState.INVALID_CURSOR_STATE);
        }
        if (!doingUpdates) {
            return;
        }
        Map<String, Integer> assignments = pendingColumns();
        String sql = updateSql(assignments);
        try (PreparedStatement statement = owner.connection.prepareStatement(sql)) {
            int parameter = 1;
            for (int column : assignments.values()) {
                statement.setObject(parameter++, pending.get(column));
            }
            bindKey(statement, parameter);
            try (ResultSet returned = statement.executeQuery()) {
                if (returned.next()) {
                    replaceRow((RsCore) returned);
                }
            }
        }
        pending.clear();
        doingUpdates = false;
    }

    void deleteRow() throws SQLException {
        checkUpdateable();
        if (onInsertRow) {
            throw new PSQLException(DELETE_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
        }
        if (owner.row < 0 || owner.row >= owner.rowCount) {
            throw new PSQLException(DELETE_OFF_ROW, PSQLState.INVALID_CURSOR_STATE);
        }
        String sql = "DELETE FROM " + tableName + keyClause();
        try (PreparedStatement statement = owner.connection.prepareStatement(sql)) {
            bindKey(statement, 1);
            statement.executeUpdate();
        }
        EditableResultData store = editable();
        store.removeRow(owner.row);
        owner.rowCount = store.rowCount();
        owner.row--;
        onInsertRow = false;
        doingUpdates = false;
        pending.clear();
    }

    void refreshRow() throws SQLException {
        checkUpdateable();
        if (onInsertRow) {
            throw new PSQLException(REFRESH_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
        }
        if (owner.row < 0 || owner.row >= owner.rowCount) {
            return;
        }
        String sql = "SELECT " + returningList() + " FROM " + tableName + keyClause();
        try (PreparedStatement statement = owner.connection.prepareStatement(sql)) {
            bindKey(statement, 1);
            try (ResultSet fetched = statement.executeQuery()) {
                if (fetched.next()) {
                    replaceRow((RsCore) fetched);
                }
            }
        }
    }

    void insertRow() throws SQLException {
        checkUpdateable();
        if (!onInsertRow) {
            throw new PSQLException(NOT_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
        }
        if (pending.isEmpty()) {
            throw new PSQLException(NO_VALUES, PSQLState.INVALID_PARAMETER_VALUE);
        }
        Map<String, Integer> columns = pendingColumns();
        String sql = insertSql(columns);
        try (PreparedStatement statement = owner.connection.prepareStatement(sql)) {
            int parameter = 1;
            for (int column : columns.values()) {
                statement.setObject(parameter++, pending.get(column));
            }
            try (ResultSet returned = statement.executeQuery()) {
                if (returned.next()) {
                    appendRow((RsCore) returned);
                }
            }
        }
        pending.clear();
    }

    // The fields are published only after both lookups and the key choice succeed, so a
    // later call retries an analysis that failed.
    private void analyse() throws SQLException {
        int origin = singleOrigin();
        String oid = Integer.toUnsignedString(origin);
        PqResult relation = owner.connection.queryOwn(RELATION, oid);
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
                : owner.connection.escapeIdentifier(relation.string(0, 0)) + "."
                        + owner.connection.escapeIdentifier(relation.string(0, 1));
        int[] baseAttnums = baseAttributes(origin);
        String[] baseNames = baseNames(baseAttnums, attributes, attributeNames);
        PqResult indexes = owner.connection.queryOwn(KEY_INDEXES, oid);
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
        tableName = name;
        keyColumns = key;
        baseColumnNames = baseNames;
        analysed = true;
    }

    // The one table the result selects from; no origin and mixed origins are both rejected.
    private int singleOrigin() throws SQLException {
        int origin = 0;
        for (int column = 0; column < owner.data.columnCount(); column++) {
            int oid = owner.data.tableOid(column);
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
        int[] baseAttnums = new int[owner.data.columnCount()];
        for (int column = 0; column < baseAttnums.length; column++) {
            baseAttnums[column] = owner.data.tableOid(column) == origin
                    ? owner.data.tableColumn(column) : 0;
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

    // Returns the mutable row store, copying the data on the first change; rows hidden by
    // maxRows stay hidden.
    private EditableResultData editable() {
        if (owner.data instanceof EditableResultData existing) {
            return existing;
        }
        EditableResultData copy = new EditableResultData(owner.data);
        while (copy.rowCount() > owner.rowCount) {
            copy.removeRow(copy.rowCount() - 1);
        }
        owner.data = copy;
        owner.rowCount = copy.rowCount();
        return copy;
    }

    // Binds the current row's key values in key-column order before any row replacement.
    private void bindKey(PreparedStatement statement, int firstParameter) throws SQLException {
        int parameter = firstParameter;
        for (int column : keyColumns) {
            statement.setObject(parameter++, owner.getObject(column));
        }
    }

    // Builds the quoted, comma-separated base columns for RETURNING in result-column order.
    private String returningList() throws SQLException {
        StringBuilder list = new StringBuilder();
        for (String name : baseColumnNames) {
            if (name != null) {
                if (list.length() > 0) {
                    list.append(", ");
                }
                list.append(owner.connection.escapeIdentifier(name));
            }
        }
        return list.toString();
    }

    // Maps distinct pending base columns to their result columns in result-column order; a
    // duplicated base name keeps its first position and takes the later pending value.
    private Map<String, Integer> pendingColumns() {
        Map<String, Integer> columns = new LinkedHashMap<>();
        for (int column = 1; column <= owner.data.columnCount(); column++) {
            if (pending.containsKey(column)) {
                columns.put(baseColumnNames[column - 1], column);
            }
        }
        return columns;
    }

    private String updateSql(Map<String, Integer> assignments) throws SQLException {
        StringBuilder sql = new StringBuilder("UPDATE ").append(tableName).append(" SET ");
        boolean first = true;
        for (String name : assignments.keySet()) {
            if (!first) {
                sql.append(", ");
            }
            first = false;
            sql.append(owner.connection.escapeIdentifier(name)).append(" = ?");
        }
        return sql.append(keyClause()).append(" RETURNING ").append(returningList()).toString();
    }

    private String insertSql(Map<String, Integer> columns) throws SQLException {
        StringBuilder sql = new StringBuilder("INSERT INTO ").append(tableName).append(" (");
        boolean first = true;
        for (String name : columns.keySet()) {
            if (!first) {
                sql.append(", ");
            }
            first = false;
            sql.append(owner.connection.escapeIdentifier(name));
        }
        sql.append(") VALUES (");
        for (int parameter = 0; parameter < columns.size(); parameter++) {
            if (parameter > 0) {
                sql.append(", ");
            }
            sql.append('?');
        }
        return sql.append(") RETURNING ").append(returningList()).toString();
    }

    private String keyClause() throws SQLException {
        StringBuilder clause = new StringBuilder(" WHERE ");
        for (int position = 0; position < keyColumns.length; position++) {
            if (position > 0) {
                clause.append(" AND ");
            }
            String name = baseColumnNames[keyColumns[position] - 1];
            clause.append(owner.connection.escapeIdentifier(name)).append(" = ?");
        }
        return clause.toString();
    }

    // Replaces the current row with the returned row's raw text in result-column order;
    // expression columns keep their old text.
    private void replaceRow(RsCore returned) {
        String[] values = new String[owner.data.columnCount()];
        for (int column = 0; column < values.length; column++) {
            values[column] = owner.data.string(owner.row, column);
        }
        int returnedColumn = 0;
        for (int column = 0; column < values.length; column++) {
            if (baseColumnNames[column] != null) {
                values[column] = returned.data.string(0, returnedColumn++);
            }
        }
        editable().setRow(owner.row, values);
    }

    // Appends the returned row in result-column order; expression columns stay null.
    private void appendRow(RsCore returned) {
        String[] values = new String[owner.data.columnCount()];
        int returnedColumn = 0;
        for (int column = 0; column < values.length; column++) {
            if (baseColumnNames[column] != null) {
                values[column] = returned.data.string(0, returnedColumn++);
            }
        }
        EditableResultData store = editable();
        store.addRow(values);
        owner.rowCount = store.rowCount();
    }

    // Reads at most length characters; a reader ending early yields a shorter string.
    private static String readText(Reader reader, int length) throws SQLException {
        char[] buffer = new char[length];
        int count = 0;
        try {
            while (count < length) {
                int n = reader.read(buffer, count, length - count);
                if (n < 0) {
                    break;
                }
                count += n;
            }
        } catch (IOException e) {
            throw new PSQLException(READER_FAILED, PSQLState.UNEXPECTED_ERROR, e);
        }
        return new String(buffer, 0, count);
    }

    // Reads at most length bytes; a stream ending early yields a shorter array.
    private static byte[] readBytes(InputStream stream, int length) throws SQLException {
        byte[] buffer = new byte[length];
        int count = 0;
        try {
            while (count < length) {
                int n = stream.read(buffer, count, length - count);
                if (n < 0) {
                    break;
                }
                count += n;
            }
        } catch (IOException e) {
            throw new PSQLException(STREAM_FAILED, PSQLState.UNEXPECTED_ERROR, e);
        }
        return count == length ? buffer : Arrays.copyOf(buffer, count);
    }
}
