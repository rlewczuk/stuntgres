package org.stuntgres.jdbc;

import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.LinkedHashMap;
import java.util.Map;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The insert row of an updatable result set: {@code insertRow} inserts the pending values
 * and appends the row the server returned, leaving the cursor on the insert row. The
 * caller holds {@code connection.lock}.
 */
abstract class RsUpdInsert extends RsUpdRows {
    private static final String NOT_ON_INSERT_ROW = "Not on the insert row.";
    private static final String NO_VALUES =
            "You must specify at least one column value to insert a row.";

    RsUpdInsert(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public void insertRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            if (!onInsertRow) {
                throw new PSQLException(NOT_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
            }
            if (pending.isEmpty()) {
                throw new PSQLException(NO_VALUES, PSQLState.INVALID_PARAMETER_VALUE);
            }
            Map<String, Integer> columns = insertColumns();
            String sql = insertSql(columns);
            try (PreparedStatement statement = connection.prepareStatement(sql)) {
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
            clearPending();
        } finally {
            connection.lock.unlock();
        }
    }

    /**
     * Maps the distinct pending base columns to their result columns in result-column
     * order; a duplicated base name keeps its first position and takes the later value.
     *
     * @return the base column names in insert order
     */
    private Map<String, Integer> insertColumns() {
        Map<String, Integer> columns = new LinkedHashMap<>();
        for (int column = 1; column <= data.columnCount(); column++) {
            if (pending.containsKey(column)) {
                columns.put(baseColumnNames[column - 1], column);
            }
        }
        return columns;
    }

    /**
     * Builds {@code INSERT INTO <table> (<columns>) VALUES (?, ...) RETURNING <columns>}.
     *
     * @param columns the distinct base columns to insert, in insert order
     * @return the statement text
     * @throws SQLException if an identifier cannot be quoted
     */
    private String insertSql(Map<String, Integer> columns) throws SQLException {
        StringBuilder sql = new StringBuilder("INSERT INTO ").append(tableName).append(" (");
        boolean first = true;
        for (String name : columns.keySet()) {
            if (!first) {
                sql.append(", ");
            }
            first = false;
            sql.append(connection.escapeIdentifier(name));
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

    /**
     * Appends the returned row in result-column order; expression columns have no stored
     * value and stay null.
     *
     * @param returned the result set holding the inserted row
     */
    private void appendRow(RsCore returned) {
        String[] values = new String[data.columnCount()];
        int returnedColumn = 0;
        for (int column = 0; column < values.length; column++) {
            if (baseColumnNames[column] != null) {
                values[column] = returned.data.string(0, returnedColumn++);
            }
        }
        EditableResultData store = editable();
        store.addRow(values);
        rowCount = store.rowCount();
    }
}