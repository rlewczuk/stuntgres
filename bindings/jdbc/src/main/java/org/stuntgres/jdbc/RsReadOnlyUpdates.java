package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.Reader;
import java.math.BigDecimal;
import java.sql.Array;
import java.sql.Date;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Read-only result-set operations and the hooks for updatable result sets. */
abstract class RsReadOnlyUpdates extends RsObjectGetters {
    RsReadOnlyUpdates(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    // The caller holds connection.lock and has checked that the result set is open.
    void checkUpdateable() throws SQLException {
        throw new PSQLException("A ResultSet with concurrency CONCUR_READ_ONLY cannot be updated.",
                PSQLState.INVALID_CURSOR_STATE);
    }

    // The caller holds connection.lock and has checked that the result set is open.
    void updateValue(int columnIndex, Object value) throws SQLException {
        checkUpdateable();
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
        updateStream(columnIndex, stream);
    }

    @Override
    public void updateBinaryStream(int columnIndex, InputStream stream, int length)
            throws SQLException {
        updateStream(columnIndex, stream);
    }

    @Override
    public void updateCharacterStream(int columnIndex, Reader reader, int length)
            throws SQLException {
        updateStream(columnIndex, reader);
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

    // Delegate to the indexed overloads so an updatable result set can consume the length.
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
        checkRowOperation();
    }

    @Override
    public void updateRow() throws SQLException {
        checkRowOperation();
    }

    @Override
    public void deleteRow() throws SQLException {
        checkRowOperation();
    }

    @Override
    public void refreshRow() throws SQLException {
        checkRowOperation();
    }

    @Override
    public void cancelRowUpdates() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (concurrency == ResultSet.CONCUR_READ_ONLY && row >= 0 && row < rowCount) {
                return;
            }
            checkUpdateable();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void moveToInsertRow() throws SQLException {
        checkRowOperation();
    }

    @Override
    public void moveToCurrentRow() throws SQLException {
        checkRowOperation();
    }

    @Override
    public boolean rowUpdated() throws SQLException {
        return readOnlyRowFlag();
    }

    @Override
    public boolean rowInserted() throws SQLException {
        return readOnlyRowFlag();
    }

    @Override
    public boolean rowDeleted() throws SQLException {
        return readOnlyRowFlag();
    }

    private void updateColumn(int columnIndex, Object value) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            updateValue(columnIndex, value);
        } finally {
            connection.lock.unlock();
        }
    }

    private void updateColumn(String columnLabel, Object value) throws SQLException {
        connection.lock.lock();
        try {
            updateValue(findColumn(columnLabel), value);
        } finally {
            connection.lock.unlock();
        }
    }

    private void updateStream(int columnIndex, Object stream) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
            updateValue(columnIndex, stream);
        } finally {
            connection.lock.unlock();
        }
    }

    private void checkRowOperation() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            checkUpdateable();
        } finally {
            connection.lock.unlock();
        }
    }

    private boolean readOnlyRowFlag() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return false;
        } finally {
            connection.lock.unlock();
        }
    }
}
