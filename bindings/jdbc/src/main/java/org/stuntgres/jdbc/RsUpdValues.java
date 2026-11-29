package org.stuntgres.jdbc;

import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.Reader;
import java.nio.charset.StandardCharsets;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.Map;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Pending values and the insert-row cursor state of an updatable result set. Updates are
 * held by column index until a row operation consumes them; the cursor row is unchanged
 * while the insert row is selected. Applying the values is a later part.
 */
abstract class RsUpdValues extends RsUpdatable {
    private static final String ROW_REQUIRED = "Cannot update the ResultSet because it is "
            + "either before the start or after the end of the results.";
    private static final String CANNOT_MOVE =
            "Can't use relative move methods while on the insert row.";
    private static final String CANCEL_ON_INSERT_ROW =
            "Cannot call cancelRowUpdates() when on the insert row.";
    private static final String EXPRESSION_COLUMN = "An expression column cannot be updated.";
    private static final String READER_FAILED = "The reader could not be read.";
    private static final String STREAM_FAILED = "The stream could not be read.";

    /** Pending values by one-based result column index; a null value is SQL NULL. */
    final Map<Integer, Object> pending = new LinkedHashMap<>();
    /** True while the cursor is on the insert row. */
    boolean onInsertRow;
    /**
     * True when the last recorded update targeted a current row rather than the insert
     * row. Pending values may still be present while it is false, both on the insert row
     * and after leaving it.
     */
    boolean doingUpdates;

    RsUpdValues(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows,
                maxFieldSize);
    }

    /** Discards every pending value. The caller holds connection.lock. */
    final void clearPending() {
        pending.clear();
    }

    /**
     * Records one pending value for the current row or the insert row: 24000 off a row,
     * on an expression column or for a read-only set, and 22023 for a bad index. The
     * caller holds connection.lock and has checked that the result set is open.
     *
     * @param columnIndex the one-based result column index
     * @param value the value to store, or null for SQL NULL
     */
    @Override
    void updateValue(int columnIndex, Object value) throws SQLException {
        checkUpdateable();
        if (!onInsertRow && (row < 0 || row >= rowCount)) {
            throw new PSQLException(ROW_REQUIRED, PSQLState.INVALID_CURSOR_STATE);
        }
        if (columnIndex < 1 || columnIndex > data.columnCount()) {
            throw Errors.columnIndex(columnIndex, data.columnCount());
        }
        if (baseColumnNames[columnIndex - 1] == null) {
            throw new PSQLException(EXPRESSION_COLUMN, PSQLState.INVALID_CURSOR_STATE);
        }
        doingUpdates = !onInsertRow;
        pending.put(columnIndex, value);
    }

    @Override
    public void updateAsciiStream(int columnIndex, InputStream stream, int length)
            throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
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
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void updateBinaryStream(int columnIndex, InputStream stream, int length)
            throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            if (stream == null) {
                updateValue(columnIndex, null);
                return;
            }
            if (length < 0) {
                throw Errors.invalidValue("length", length);
            }
            updateValue(columnIndex, readBytes(stream, length));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void updateCharacterStream(int columnIndex, Reader reader, int length)
            throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            if (reader == null) {
                updateValue(columnIndex, null);
                return;
            }
            if (length < 0) {
                throw Errors.invalidValue("length", length);
            }
            updateValue(columnIndex, readText(reader, length));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void moveToInsertRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            clearPending();
            onInsertRow = true;
            doingUpdates = false;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void moveToCurrentRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            clearPending();
            onInsertRow = false;
            doingUpdates = false;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void cancelRowUpdates() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (onInsertRow) {
                throw new PSQLException(CANCEL_ON_INSERT_ROW, PSQLState.INVALID_CURSOR_STATE);
            }
            if (concurrency == ResultSet.CONCUR_READ_ONLY && row >= 0 && row < rowCount) {
                return;
            }
            checkUpdateable();
            clearPending();
            doingUpdates = false;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return onInsertRow ? 0 : super.getRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isBeforeFirst() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow && super.isBeforeFirst();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isAfterLast() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow && super.isAfterLast();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isFirst() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow && super.isFirst();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isLast() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow && super.isLast();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean next() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (onInsertRow) {
                throw new PSQLException(CANNOT_MOVE, PSQLState.INVALID_CURSOR_STATE);
            }
            return super.next();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean previous() throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            if (onInsertRow) {
                throw new PSQLException(CANNOT_MOVE, PSQLState.INVALID_CURSOR_STATE);
            }
            return super.previous();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean relative(int rows) throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            if (onInsertRow) {
                throw new PSQLException(CANNOT_MOVE, PSQLState.INVALID_CURSOR_STATE);
            }
            return super.relative(rows);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean first() throws SQLException {
        connection.lock.lock();
        try {
            boolean result = super.first();
            onInsertRow = false;
            return result;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean last() throws SQLException {
        connection.lock.lock();
        try {
            boolean result = super.last();
            onInsertRow = false;
            return result;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void beforeFirst() throws SQLException {
        connection.lock.lock();
        try {
            super.beforeFirst();
            onInsertRow = false;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void afterLast() throws SQLException {
        connection.lock.lock();
        try {
            super.afterLast();
            onInsertRow = false;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean absolute(int index) throws SQLException {
        connection.lock.lock();
        try {
            boolean result = super.absolute(index);
            onInsertRow = false;
            return result;
        } finally {
            connection.lock.unlock();
        }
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