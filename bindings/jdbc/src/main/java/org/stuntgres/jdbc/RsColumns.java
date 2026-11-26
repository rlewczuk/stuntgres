package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import org.stuntgres.PGProperty;
import org.stuntgres.core.ConversionContext;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeTable;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Column lookup and unconverted cell access on the current result data. */
abstract class RsColumns extends RsScroll {
    private static final Object MISSING_TYPE = new Object();

    // Guarded by connection.lock, along with the cursor and data in RsCore.
    private Map<String, Integer> columnIndexes;
    private Object[] columnTypes;
    private boolean lastValueWasNull;

    RsColumns(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    // The caller of a package-private accessor holds connection.lock.
    final String text(int columnIndex) throws SQLException {
        String value = dataAfterCheck(columnIndex).string(row, columnIndex - 1);
        lastValueWasNull = value == null;
        return value;
    }

    final byte[] raw(int columnIndex) throws SQLException {
        byte[] value = dataAfterCheck(columnIndex).bytes(row, columnIndex - 1);
        lastValueWasNull = value == null;
        return value;
    }

    private ResultData dataAfterCheck(int columnIndex) throws SQLException {
        checkOpen();
        if (row < 0 || row >= rowCount) {
            throw new PSQLException("The ResultSet is not positioned on a row; call next() first.",
                    PSQLState.INVALID_CURSOR_STATE);
        }
        int count = data.columnCount();
        if (columnIndex < 1 || columnIndex > count) {
            throw Errors.columnIndex(columnIndex, count);
        }
        return data;
    }

    // These descriptor accessors use an index already validated by a cell read.
    final int oid(int columnIndex) {
        return data.typeOid(columnIndex - 1);
    }

    final int typmod(int columnIndex) {
        return data.typeModifier(columnIndex - 1);
    }

    final PgType pgType(int columnIndex) throws SQLException {
        int offset = columnIndex - 1;
        Object cached = columnTypes == null ? null : columnTypes[offset];
        if (cached != null) {
            return cached == MISSING_TYPE ? null : (PgType) cached;
        }
        PgType type = TypeTable.find(oid(columnIndex), connection.typeLookup());
        if (columnTypes == null) {
            columnTypes = new Object[data.columnCount()];
        }
        columnTypes[offset] = type == null ? MISSING_TYPE : type;
        return type;
    }

    final ConversionContext context() {
        return connection.conversionContext();
    }

    @Override
    public int findColumn(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (columnIndexes == null) {
                columnIndexes = indexLabels();
            }
            Integer index = columnIndexes.get(columnLabel);
            if (index == null) {
                index = columnIndexes.get(columnLabel.toLowerCase(Locale.US));
            }
            if (index == null) {
                index = columnIndexes.get(columnLabel.toUpperCase(Locale.US));
            }
            if (index == null) {
                throw new PSQLException(
                        "The column name " + columnLabel + " was not found in this ResultSet.",
                        PSQLState.UNDEFINED_COLUMN);
            }
            return index;
        } finally {
            connection.lock.unlock();
        }
    }

    private Map<String, Integer> indexLabels() {
        boolean preserveCase = PGProperty.DISABLE_COLUMN_SANITISER.getBoolean(connection.info);
        int count = data.columnCount();
        Map<String, Integer> indexes = new HashMap<>(count * 4 / 3 + 1);
        // An earlier descriptor wins when two labels share a key.
        for (int column = count; column > 0; column--) {
            String label = data.name(column - 1);
            indexes.put(preserveCase ? label : label.toLowerCase(Locale.US), column);
        }
        return indexes;
    }

    @Override
    public boolean wasNull() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return lastValueWasNull;
        } finally {
            connection.lock.unlock();
        }
    }
}
