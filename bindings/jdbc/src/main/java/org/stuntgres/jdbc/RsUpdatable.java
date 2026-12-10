package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.Reader;
import java.math.BigDecimal;
import java.sql.Array;
import java.sql.Date;
import java.sql.SQLException;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Updatable result-set methods and insert-row cursor guards. Delegates table analysis,
 * pending cell updates, and SQL row mutations to a lazily allocated {@link UpdatableCursor}.
 */
abstract class RsUpdatable extends RsObjectGetters {
    private static final String CANNOT_MOVE =
            "Can't use relative move methods while on the insert row.";

    // Guarded by connection.lock; allocated lazily on the first update/row operation.
    private UpdatableCursor cursor;

    RsUpdatable(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    private UpdatableCursor cursor() {
        if (cursor == null) {
            cursor = new UpdatableCursor(this);
        }
        return cursor;
    }

    private boolean onInsertRow() {
        return cursor != null && cursor.onInsertRow;
    }

    private void leaveInsertRow() {
        if (cursor != null) {
            cursor.onInsertRow = false;
        }
    }

    @Override
    public void updateNull(int columnIndex) throws SQLException {
        updateColumn(columnIndex, null);
    }

    @Override
    public void updateBoolean(int columnIndex, boolean value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateByte(int columnIndex, byte value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateShort(int columnIndex, short value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateInt(int columnIndex, int value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateLong(int columnIndex, long value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateFloat(int columnIndex, float value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateDouble(int columnIndex, double value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateBigDecimal(int columnIndex, BigDecimal value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateString(int columnIndex, String value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateBytes(int columnIndex, byte[] value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateDate(int columnIndex, Date value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateTime(int columnIndex, Time value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateTimestamp(int columnIndex, Timestamp value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateAsciiStream(int columnIndex, InputStream stream, int length)
            throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().updateAsciiStream(columnIndex, stream, length);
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
            cursor().updateBinaryStream(columnIndex, stream, length);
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
            cursor().updateCharacterStream(columnIndex, reader, length);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void updateObject(int columnIndex, Object value, int scaleOrLength) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateObject(int columnIndex, Object value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateArray(int columnIndex, Array value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateSQLXML(int columnIndex, SQLXML value) throws SQLException {
        updateColumn(columnIndex, value);
    }

    @Override
    public void updateNull(String columnLabel) throws SQLException {
        updateColumn(columnLabel, null);
    }

    @Override
    public void updateBoolean(String columnLabel, boolean value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateByte(String columnLabel, byte value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateShort(String columnLabel, short value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateInt(String columnLabel, int value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateLong(String columnLabel, long value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateFloat(String columnLabel, float value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateDouble(String columnLabel, double value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateBigDecimal(String columnLabel, BigDecimal value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateString(String columnLabel, String value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateBytes(String columnLabel, byte[] value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateDate(String columnLabel, Date value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateTime(String columnLabel, Time value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateTimestamp(String columnLabel, Timestamp value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateAsciiStream(String columnLabel, InputStream stream, int length)
            throws SQLException {
        connection.lock.lock();
        try {
            updateAsciiStream(findColumn(columnLabel), stream, length);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void updateBinaryStream(String columnLabel, InputStream stream, int length)
            throws SQLException {
        connection.lock.lock();
        try {
            updateBinaryStream(findColumn(columnLabel), stream, length);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void updateCharacterStream(String columnLabel, Reader reader, int length)
            throws SQLException {
        connection.lock.lock();
        try {
            updateCharacterStream(findColumn(columnLabel), reader, length);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void updateObject(String columnLabel, Object value, int scaleOrLength)
            throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateObject(String columnLabel, Object value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateArray(String columnLabel, Array value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void updateSQLXML(String columnLabel, SQLXML value) throws SQLException {
        updateColumn(columnLabel, value);
    }

    @Override
    public void insertRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().insertRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void updateRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().updateRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void deleteRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().deleteRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void refreshRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().refreshRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void cancelRowUpdates() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().cancelRowUpdates();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void moveToInsertRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().moveToInsertRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void moveToCurrentRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().moveToCurrentRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean rowUpdated() throws SQLException {
        return rowFlag();
    }

    @Override
    public boolean rowInserted() throws SQLException {
        return rowFlag();
    }

    @Override
    public boolean rowDeleted() throws SQLException {
        return rowFlag();
    }

    @Override
    public int getRow() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return onInsertRow() ? 0 : super.getRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isBeforeFirst() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow() && super.isBeforeFirst();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isAfterLast() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow() && super.isAfterLast();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isFirst() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow() && super.isFirst();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isLast() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return !onInsertRow() && super.isLast();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean next() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (onInsertRow()) {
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
            if (onInsertRow()) {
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
            if (onInsertRow()) {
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
            leaveInsertRow();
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
            leaveInsertRow();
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
            leaveInsertRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void afterLast() throws SQLException {
        connection.lock.lock();
        try {
            super.afterLast();
            leaveInsertRow();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean absolute(int index) throws SQLException {
        connection.lock.lock();
        try {
            boolean result = super.absolute(index);
            leaveInsertRow();
            return result;
        } finally {
            connection.lock.unlock();
        }
    }

    private void updateColumn(int columnIndex, Object value) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            cursor().updateValue(columnIndex, value);
        } finally {
            connection.lock.unlock();
        }
    }

    private void updateColumn(String columnLabel, Object value) throws SQLException {
        connection.lock.lock();
        try {
            int columnIndex = findColumn(columnLabel);
            cursor().updateValue(columnIndex, value);
        } finally {
            connection.lock.unlock();
        }
    }

    private boolean rowFlag() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return false;
        } finally {
            connection.lock.unlock();
        }
    }
}
