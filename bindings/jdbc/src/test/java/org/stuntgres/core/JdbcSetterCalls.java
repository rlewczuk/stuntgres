package org.stuntgres.core;

import java.io.InputStream;
import java.io.Reader;
import java.math.BigDecimal;
import java.sql.Array;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.Date;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.SQLType;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.Calendar;

/** The setters of a real PreparedStatement at parameter index 1 (the index is ignored). */
final class JdbcSetterCalls extends SetterCalls {
    private final PreparedStatement statement;

    JdbcSetterCalls(ConversionContext context, PreparedStatement statement) {
        super(context);
        this.statement = statement;
    }

    @Override
    void setNull(int i, int sqlType) throws SQLException {
        statement.setNull(1, sqlType);
    }

    @Override
    void setNull(int i, int sqlType, String typeName) throws SQLException {
        statement.setNull(1, sqlType, typeName);
    }

    @Override
    void setBoolean(int i, boolean x) {
        try {
            statement.setBoolean(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setByte(int i, byte x) {
        try {
            statement.setByte(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setShort(int i, short x) {
        try {
            statement.setShort(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setInt(int i, int x) {
        try {
            statement.setInt(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setLong(int i, long x) {
        try {
            statement.setLong(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setFloat(int i, float x) {
        try {
            statement.setFloat(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setDouble(int i, double x) {
        try {
            statement.setDouble(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setBigDecimal(int i, BigDecimal x) {
        try {
            statement.setBigDecimal(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setString(int i, String x) {
        try {
            statement.setString(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setNString(int i, String x) throws SQLException {
        statement.setNString(1, x);
    }

    @Override
    void setBytes(int i, byte[] x) {
        try {
            statement.setBytes(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setDate(int i, Date x) {
        try {
            statement.setDate(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setDate(int i, Date x, Calendar cal) {
        try {
            statement.setDate(1, x, cal);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setTime(int i, Time x) {
        try {
            statement.setTime(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setTime(int i, Time x, Calendar cal) {
        try {
            statement.setTime(1, x, cal);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setTimestamp(int i, Timestamp x) {
        try {
            statement.setTimestamp(1, x);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setTimestamp(int i, Timestamp x, Calendar cal) {
        try {
            statement.setTimestamp(1, x, cal);
        } catch (SQLException failure) {
            JdbcSetterCalls.<RuntimeException>sneakyThrow(failure);
        }
    }

    @Override
    void setObject(int i, Object x) throws SQLException {
        statement.setObject(1, x);
    }

    @Override
    void setObject(int i, Object x, int targetSqlType) throws SQLException {
        statement.setObject(1, x, targetSqlType);
    }

    @Override
    void setObject(int i, Object x, int targetSqlType, int scale) throws SQLException {
        statement.setObject(1, x, targetSqlType, scale);
    }

    @Override
    void setObject(int i, Object x, SQLType targetSqlType) throws SQLException {
        statement.setObject(1, x, targetSqlType);
    }

    @Override
    void setObject(int i, Object x, SQLType targetSqlType, int scale) throws SQLException {
        statement.setObject(1, x, targetSqlType, scale);
    }

    @Override
    void setArray(int i, Array x) throws SQLException {
        statement.setArray(1, x);
    }

    @Override
    void setSQLXML(int i, SQLXML x) throws SQLException {
        statement.setSQLXML(1, x);
    }

    @Override
    void setURL(int i, java.net.URL x) throws SQLException {
        statement.setURL(1, x);
    }

    @Override
    void setRef(int i, java.sql.Ref x) throws SQLException {
        statement.setRef(1, x);
    }

    @Override
    void setRowId(int i, java.sql.RowId x) throws SQLException {
        statement.setRowId(1, x);
    }

    @Override
    void setBlob(int i, Blob x) throws SQLException {
        statement.setBlob(1, x);
    }

    @Override
    void setClob(int i, Clob x) throws SQLException {
        statement.setClob(1, x);
    }

    @Override
    void setClob(int i, Reader x) throws SQLException {
        statement.setClob(1, x);
    }

    @Override
    void setNClob(int i, Reader x) throws SQLException {
        statement.setNClob(1, x);
    }

    @Override
    void setAsciiStream(int i, InputStream x) throws SQLException {
        statement.setAsciiStream(1, x);
    }

    @Override
    void setAsciiStream(int i, InputStream x, int length) throws SQLException {
        statement.setAsciiStream(1, x, length);
    }

    @Override
    void setAsciiStream(int i, InputStream x, long length) throws SQLException {
        statement.setAsciiStream(1, x, length);
    }

    @Override
    @Deprecated
    void setUnicodeStream(int i, InputStream x, int length) throws SQLException {
        statement.setUnicodeStream(1, x, length);
    }

    @Override
    void setBinaryStream(int i, InputStream x) throws SQLException {
        statement.setBinaryStream(1, x);
    }

    @Override
    void setBinaryStream(int i, InputStream x, int length) throws SQLException {
        statement.setBinaryStream(1, x, length);
    }

    @Override
    void setBinaryStream(int i, InputStream x, long length) throws SQLException {
        statement.setBinaryStream(1, x, length);
    }

    @Override
    void setCharacterStream(int i, Reader x) throws SQLException {
        statement.setCharacterStream(1, x);
    }

    @Override
    void setCharacterStream(int i, Reader x, int length) throws SQLException {
        statement.setCharacterStream(1, x, length);
    }

    @Override
    void setCharacterStream(int i, Reader x, long length) throws SQLException {
        statement.setCharacterStream(1, x, length);
    }

    @Override
    void setNCharacterStream(int i, Reader x) throws SQLException {
        statement.setNCharacterStream(1, x);
    }

    @Override
    void setNCharacterStream(int i, Reader x, long length) throws SQLException {
        statement.setNCharacterStream(1, x, length);
    }

    /** Throws a checked failure from a method that declares none; the class is preserved. */
    @SuppressWarnings("unchecked")
    private static <E extends Throwable> void sneakyThrow(Throwable failure) throws E {
        throw (E) failure;
    }
}
