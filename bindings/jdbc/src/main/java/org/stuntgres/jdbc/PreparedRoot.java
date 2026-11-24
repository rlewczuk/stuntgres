package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.Reader;
import java.math.BigDecimal;
import java.net.URL;
import java.sql.Array;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.Date;
import java.sql.NClob;
import java.sql.ParameterMetaData;
import java.sql.PreparedStatement;
import java.sql.Ref;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.RowId;
import java.sql.SQLException;
import java.sql.SQLType;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.Calendar;

/**
 * Rejects operations not implemented by the prepared-statement chain.
 * Generated from JDK 17.0.13 output:
 * {@code /home/rlew/.jdks/temurin-17.0.13/bin/javap
 * --module java.sql -public java.sql.PreparedStatement}.
 */
abstract class PreparedRoot extends PgStatement implements PreparedStatement {
    PreparedRoot(PgConnection connection, String sql, int type, int concurrency, int holdability,
            String[] returningColumns) throws SQLException {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public ResultSet executeQuery() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "executeQuery()");
    }

    @Override
    public int executeUpdate() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "executeUpdate()");
    }

    @Override
    public void setNull(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNull(int, int)");
    }

    @Override
    public void setBoolean(int arg0, boolean arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setBoolean(int, boolean)");
    }

    @Override
    public void setByte(int arg0, byte arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setByte(int, byte)");
    }

    @Override
    public void setShort(int arg0, short arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setShort(int, short)");
    }

    @Override
    public void setInt(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setInt(int, int)");
    }

    @Override
    public void setLong(int arg0, long arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setLong(int, long)");
    }

    @Override
    public void setFloat(int arg0, float arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setFloat(int, float)");
    }

    @Override
    public void setDouble(int arg0, double arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setDouble(int, double)");
    }

    @Override
    public void setBigDecimal(int arg0, BigDecimal arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setBigDecimal(int, BigDecimal)");
    }

    @Override
    public void setString(int arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setString(int, String)");
    }

    @Override
    public void setBytes(int arg0, byte[] arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setBytes(int, byte[])");
    }

    @Override
    public void setDate(int arg0, Date arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setDate(int, Date)");
    }

    @Override
    public void setTime(int arg0, Time arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setTime(int, Time)");
    }

    @Override
    public void setTimestamp(int arg0, Timestamp arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setTimestamp(int, Timestamp)");
    }

    @Override
    public void setAsciiStream(int arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setAsciiStream(int, InputStream, int)");
    }

    @Override
    @Deprecated
    public void setUnicodeStream(int arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setUnicodeStream(int, InputStream, int)");
    }

    @Override
    public void setBinaryStream(int arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setBinaryStream(int, InputStream, int)");
    }

    @Override
    public void clearParameters() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "clearParameters()");
    }

    @Override
    public void setObject(int arg0, Object arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setObject(int, Object, int)");
    }

    @Override
    public void setObject(int arg0, Object arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setObject(int, Object)");
    }

    @Override
    public boolean execute() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "execute()");
    }

    @Override
    public void addBatch() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "addBatch()");
    }

    @Override
    public void setCharacterStream(int arg0, Reader arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setCharacterStream(int, Reader, int)");
    }

    @Override
    public void setRef(int arg0, Ref arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setRef(int, Ref)");
    }

    @Override
    public void setBlob(int arg0, Blob arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setBlob(int, Blob)");
    }

    @Override
    public void setClob(int arg0, Clob arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setClob(int, Clob)");
    }

    @Override
    public void setArray(int arg0, Array arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setArray(int, Array)");
    }

    @Override
    public ResultSetMetaData getMetaData() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "getMetaData()");
    }

    @Override
    public void setDate(int arg0, Date arg1, Calendar arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setDate(int, Date, Calendar)");
    }

    @Override
    public void setTime(int arg0, Time arg1, Calendar arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setTime(int, Time, Calendar)");
    }

    @Override
    public void setTimestamp(int arg0, Timestamp arg1, Calendar arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setTimestamp(int, Timestamp, Calendar)");
    }

    @Override
    public void setNull(int arg0, int arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNull(int, int, String)");
    }

    @Override
    public void setURL(int arg0, URL arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setURL(int, URL)");
    }

    @Override
    public ParameterMetaData getParameterMetaData() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "getParameterMetaData()");
    }

    @Override
    public void setRowId(int arg0, RowId arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setRowId(int, RowId)");
    }

    @Override
    public void setNString(int arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNString(int, String)");
    }

    @Override
    public void setNCharacterStream(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setNCharacterStream(int, Reader, long)");
    }

    @Override
    public void setNClob(int arg0, NClob arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNClob(int, NClob)");
    }

    @Override
    public void setClob(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setClob(int, Reader, long)");
    }

    @Override
    public void setBlob(int arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setBlob(int, InputStream, long)");
    }

    @Override
    public void setNClob(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNClob(int, Reader, long)");
    }

    @Override
    public void setSQLXML(int arg0, SQLXML arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setSQLXML(int, SQLXML)");
    }

    @Override
    public void setObject(int arg0, Object arg1, int arg2, int arg3) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setObject(int, Object, int, int)");
    }

    @Override
    public void setAsciiStream(int arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setAsciiStream(int, InputStream, long)");
    }

    @Override
    public void setBinaryStream(int arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setBinaryStream(int, InputStream, long)");
    }

    @Override
    public void setCharacterStream(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setCharacterStream(int, Reader, long)");
    }

    @Override
    public void setAsciiStream(int arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setAsciiStream(int, InputStream)");
    }

    @Override
    public void setBinaryStream(int arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setBinaryStream(int, InputStream)");
    }

    @Override
    public void setCharacterStream(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setCharacterStream(int, Reader)");
    }

    @Override
    public void setNCharacterStream(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNCharacterStream(int, Reader)");
    }

    @Override
    public void setClob(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setClob(int, Reader)");
    }

    @Override
    public void setBlob(int arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setBlob(int, InputStream)");
    }

    @Override
    public void setNClob(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNClob(int, Reader)");
    }

    @Override
    public void setObject(int arg0, Object arg1, SQLType arg2, int arg3) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setObject(int, Object, SQLType, int)");
    }

    @Override
    public void setObject(int arg0, Object arg1, SQLType arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setObject(int, Object, SQLType)");
    }

    @Override
    public long executeLargeUpdate() throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "executeLargeUpdate()");
    }
}
