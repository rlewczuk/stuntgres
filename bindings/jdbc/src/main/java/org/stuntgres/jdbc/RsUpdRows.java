package org.stuntgres.jdbc;

import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.LinkedHashMap;
import java.util.Map;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The row operations of an updatable result set: {@code updateRow}, {@code deleteRow} and
 * {@code refreshRow}. Each operation addresses the current row by its key columns, and the
 * first successful change replaces the row store with a mutable text copy. The caller
 * holds {@code connection.lock}.
 */
abstract class RsUpdRows extends RsUpdValues {
    private static final String UPDATE_ON_INSERT_ROW =
            "updateRow cannot be called on the insert row.";
    private static final String UPDATE_OFF_ROW =
            "updateRow requires the cursor to be on a row.";
    private static final String DELETE_ON_INSERT_ROW =
            "Cannot call deleteRow() when on the insert row.";
    private static final String DELETE_OFF_ROW =
            "deleteRow requires the cursor to be on a row.";
    private static final String REFRESH_ON_INSERT_ROW = "Can't refresh the insert row.";

    RsUpdRows(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    /**
     * Returns the mutable row store, copying the data on the first change; rows hidden by
     * {@code maxRows} stay hidden. The caller holds {@code connection.lock}.
     *
     * @return the row store
     */
    final EditableResultData editable() {
        if (data instanceof EditableResultData existing) {
            return existing;
        }
        EditableResultData copy = new EditableResultData(data);
        while (copy.rowCount() > rowCount) {
            copy.removeRow(copy.rowCount() - 1);
        }
        data = copy;
        rowCount = copy.rowCount();
        return copy;
    }

    /**
     * Binds the current row's key values in key-column order. The caller holds
     * {@code connection.lock} and binds before any row replacement.
     *
     * @param statement the statement to bind
     * @param firstParameter the parameter index of the first key value
     * @throws SQLException if a key value cannot be read or bound
     */
    final void bindKey(PreparedStatement statement, int firstParameter) throws SQLException {
        int parameter = firstParameter;
        for (int column : keyColumns) {
            statement.setObject(parameter++, getObject(column));
        }
    }

    /**
     * Builds the quoted, comma-separated base columns for a {@code RETURNING} clause in
     * result-column order. Expression columns have no base name and are omitted.
     *
     * @return the column list
     * @throws SQLException if an identifier cannot be quoted
     */
    final String returningList() throws SQLException {
        StringBuilder list = new StringBuilder();
        for (String name : baseColumnNames) {
            if (name != null) {
                if (list.length() > 0) {
                    list.append(", ");
                }
                list.append(connection.escapeIdentifier(name));
            }
        }
        return list.toString();
    }

    @Override
    public void updateRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            if (onInsertRow) {
                throw new PSQLException(UPDATE_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
            }
            if (row < 0 || row >= rowCount) {
                throw new PSQLException(UPDATE_OFF_ROW, PSQLState.INVALID_CURSOR_STATE);
            }
            if (!doingUpdates) {
                return;
            }
            Map<String, Integer> assignments = pendingColumns();
            String sql = updateSql(assignments);
            try (PreparedStatement statement = connection.prepareStatement(sql)) {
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
            clearPending();
            doingUpdates = false;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void deleteRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            if (onInsertRow) {
                throw new PSQLException(DELETE_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
            }
            if (row < 0 || row >= rowCount) {
                throw new PSQLException(DELETE_OFF_ROW, PSQLState.INVALID_CURSOR_STATE);
            }
            String sql = "DELETE FROM " + tableName + keyClause();
            try (PreparedStatement statement = connection.prepareStatement(sql)) {
                bindKey(statement, 1);
                statement.executeUpdate();
            }
            EditableResultData store = editable();
            store.removeRow(row);
            rowCount = store.rowCount();
            row--;
            onInsertRow = false;
            doingUpdates = false;
            clearPending();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void refreshRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            if (onInsertRow) {
                throw new PSQLException(REFRESH_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
            }
            if (row < 0 || row >= rowCount) {
                return;
            }
            String sql = "SELECT " + returningList() + " FROM " + tableName + keyClause();
            try (PreparedStatement statement = connection.prepareStatement(sql)) {
                bindKey(statement, 1);
                try (ResultSet fetched = statement.executeQuery()) {
                    if (fetched.next()) {
                        replaceRow((RsCore) fetched);
                    }
                }
            }
        } finally {
            connection.lock.unlock();
        }
    }

    /**
     * Maps distinct pending base columns to their result columns in result-column order; a
     * duplicated base name keeps its first position and takes the later pending value.
     *
     * @return the base column names in assignment order
     */
    private Map<String, Integer> pendingColumns() {
        Map<String, Integer> columns = new LinkedHashMap<>();
        for (int column = 1; column <= data.columnCount(); column++) {
            if (pending.containsKey(column)) {
                columns.put(baseColumnNames[column - 1], column);
            }
        }
        return columns;
    }

    /**
     * Builds {@code UPDATE <table> SET ... WHERE ... RETURNING ...}.
     *
     * @param assignments the distinct base columns to assign, in assignment order
     * @return the statement text
     * @throws SQLException if an identifier cannot be quoted
     */
    private String updateSql(Map<String, Integer> assignments) throws SQLException {
        StringBuilder sql = new StringBuilder("UPDATE ").append(tableName).append(" SET ");
        boolean first = true;
        for (String name : assignments.keySet()) {
            if (!first) {
                sql.append(", ");
            }
            first = false;
            sql.append(connection.escapeIdentifier(name)).append(" = ?");
        }
        return sql.append(keyClause()).append(" RETURNING ").append(returningList()).toString();
    }

    /**
     * Builds {@code WHERE <key> = ? AND ...} in key-column order.
     *
     * @return the filter clause
     * @throws SQLException if an identifier cannot be quoted
     */
    private String keyClause() throws SQLException {
        StringBuilder clause = new StringBuilder(" WHERE ");
        for (int position = 0; position < keyColumns.length; position++) {
            if (position > 0) {
                clause.append(" AND ");
            }
            String name = baseColumnNames[keyColumns[position] - 1];
            clause.append(connection.escapeIdentifier(name)).append(" = ?");
        }
        return clause.toString();
    }

    /**
     * Replaces the current row with the returned row's raw text in result-column order;
     * expression columns keep their old text.
     *
     * @param returned the result set holding the returned row
     * @throws SQLException if a cell cannot be read or stored
     */
    private void replaceRow(RsCore returned) throws SQLException {
        String[] values = new String[data.columnCount()];
        for (int column = 0; column < values.length; column++) {
            values[column] = data.string(row, column);
        }
        int returnedColumn = 0;
        for (int column = 0; column < values.length; column++) {
            if (baseColumnNames[column] != null) {
                values[column] = returned.data.string(0, returnedColumn++);
            }
        }
        editable().setRow(row, values);
    }
}