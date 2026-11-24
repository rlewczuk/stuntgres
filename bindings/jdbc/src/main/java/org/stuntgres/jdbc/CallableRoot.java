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
import java.sql.Ref;
import java.sql.RowId;
import java.sql.SQLException;
import java.sql.SQLType;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.Calendar;
import java.util.Map;
import org.stuntgres.core.CallEscape;

/**
 * Rejects operations declared by CallableStatement until a later stage implements them.
 * Generated from the CallableStatement block in
 * {@code .cswd/tmp/JDBC-DESIGN-FEATURES/javap-java.sql.txt}, matched to JDK 17.0.13 output:
 * {@code /home/rlew/.jdks/temurin-17.0.13/bin/javap
 * --module java.sql -public java.sql.CallableStatement}.
 * Deprecation comes from the corresponding {@code -v} output.
 */
abstract class CallableRoot extends PgPreparedStatement {
    private static final String[] NO_RETURNING_COLUMNS = new String[0];

    CallableRoot(PgConnection connection, CallEscape call, int type, int concurrency,
            int holdability) throws SQLException {
        super(connection, call.sql(), type, concurrency, holdability, NO_RETURNING_COLUMNS);
    }

    public void registerOutParameter(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "registerOutParameter(int, int)");
    }

    public void registerOutParameter(int arg0, int arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(int, int, int)");
    }

    public boolean wasNull() throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "wasNull()");
    }

    public String getString(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getString(int)");
    }

    public boolean getBoolean(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBoolean(int)");
    }

    public byte getByte(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getByte(int)");
    }

    public short getShort(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getShort(int)");
    }

    public int getInt(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getInt(int)");
    }

    public long getLong(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getLong(int)");
    }

    public float getFloat(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getFloat(int)");
    }

    public double getDouble(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getDouble(int)");
    }

    @Deprecated
    public BigDecimal getBigDecimal(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBigDecimal(int, int)");
    }

    public byte[] getBytes(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBytes(int)");
    }

    public Date getDate(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getDate(int)");
    }

    public Time getTime(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTime(int)");
    }

    public Timestamp getTimestamp(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTimestamp(int)");
    }

    public Object getObject(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getObject(int)");
    }

    public BigDecimal getBigDecimal(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBigDecimal(int)");
    }

    public Object getObject(int arg0, Map<String, Class<?>> arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getObject(int, Map)");
    }

    public Ref getRef(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getRef(int)");
    }

    public Blob getBlob(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBlob(int)");
    }

    public Clob getClob(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getClob(int)");
    }

    public Array getArray(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getArray(int)");
    }

    public Date getDate(int arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getDate(int, Calendar)");
    }

    public Time getTime(int arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTime(int, Calendar)");
    }

    public Timestamp getTimestamp(int arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTimestamp(int, Calendar)");
    }

    public void registerOutParameter(int arg0, int arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(int, int, String)");
    }

    public void registerOutParameter(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "registerOutParameter(String, int)");
    }

    public void registerOutParameter(String arg0, int arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(String, int, int)");
    }

    public void registerOutParameter(String arg0, int arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(String, int, String)");
    }

    public URL getURL(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getURL(int)");
    }

    public void setURL(String arg0, URL arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setURL(String, URL)");
    }

    public void setNull(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setNull(String, int)");
    }

    public void setBoolean(String arg0, boolean arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setBoolean(String, boolean)");
    }

    public void setByte(String arg0, byte arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setByte(String, byte)");
    }

    public void setShort(String arg0, short arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setShort(String, short)");
    }

    public void setInt(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setInt(String, int)");
    }

    public void setLong(String arg0, long arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setLong(String, long)");
    }

    public void setFloat(String arg0, float arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setFloat(String, float)");
    }

    public void setDouble(String arg0, double arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setDouble(String, double)");
    }

    public void setBigDecimal(String arg0, BigDecimal arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setBigDecimal(String, BigDecimal)");
    }

    public void setString(String arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setString(String, String)");
    }

    public void setBytes(String arg0, byte[] arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setBytes(String, byte[])");
    }

    public void setDate(String arg0, Date arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setDate(String, Date)");
    }

    public void setTime(String arg0, Time arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setTime(String, Time)");
    }

    public void setTimestamp(String arg0, Timestamp arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setTimestamp(String, Timestamp)");
    }

    public void setAsciiStream(String arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setAsciiStream(String, InputStream, int)");
    }

    public void setBinaryStream(String arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setBinaryStream(String, InputStream, int)");
    }

    public void setObject(String arg0, Object arg1, int arg2, int arg3) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setObject(String, Object, int, int)");
    }

    public void setObject(String arg0, Object arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setObject(String, Object, int)");
    }

    public void setObject(String arg0, Object arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setObject(String, Object)");
    }

    public void setCharacterStream(String arg0, Reader arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setCharacterStream(String, Reader, int)");
    }

    public void setDate(String arg0, Date arg1, Calendar arg2) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setDate(String, Date, Calendar)");
    }

    public void setTime(String arg0, Time arg1, Calendar arg2) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setTime(String, Time, Calendar)");
    }

    public void setTimestamp(String arg0, Timestamp arg1, Calendar arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setTimestamp(String, Timestamp, Calendar)");
    }

    public void setNull(String arg0, int arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setNull(String, int, String)");
    }

    public String getString(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getString(String)");
    }

    public boolean getBoolean(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBoolean(String)");
    }

    public byte getByte(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getByte(String)");
    }

    public short getShort(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getShort(String)");
    }

    public int getInt(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getInt(String)");
    }

    public long getLong(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getLong(String)");
    }

    public float getFloat(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getFloat(String)");
    }

    public double getDouble(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getDouble(String)");
    }

    public byte[] getBytes(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBytes(String)");
    }

    public Date getDate(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getDate(String)");
    }

    public Time getTime(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTime(String)");
    }

    public Timestamp getTimestamp(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTimestamp(String)");
    }

    public Object getObject(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getObject(String)");
    }

    public BigDecimal getBigDecimal(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBigDecimal(String)");
    }

    public Object getObject(String arg0, Map<String, Class<?>> arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getObject(String, Map)");
    }

    public Ref getRef(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getRef(String)");
    }

    public Blob getBlob(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getBlob(String)");
    }

    public Clob getClob(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getClob(String)");
    }

    public Array getArray(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getArray(String)");
    }

    public Date getDate(String arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getDate(String, Calendar)");
    }

    public Time getTime(String arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTime(String, Calendar)");
    }

    public Timestamp getTimestamp(String arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getTimestamp(String, Calendar)");
    }

    public URL getURL(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getURL(String)");
    }

    public RowId getRowId(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getRowId(int)");
    }

    public RowId getRowId(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getRowId(String)");
    }

    public void setRowId(String arg0, RowId arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setRowId(String, RowId)");
    }

    public void setNString(String arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setNString(String, String)");
    }

    public void setNCharacterStream(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setNCharacterStream(String, Reader, long)");
    }

    public void setNClob(String arg0, NClob arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setNClob(String, NClob)");
    }

    public void setClob(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setClob(String, Reader, long)");
    }

    public void setBlob(String arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setBlob(String, InputStream, long)");
    }

    public void setNClob(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setNClob(String, Reader, long)");
    }

    public NClob getNClob(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getNClob(int)");
    }

    public NClob getNClob(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getNClob(String)");
    }

    public void setSQLXML(String arg0, SQLXML arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setSQLXML(String, SQLXML)");
    }

    public SQLXML getSQLXML(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getSQLXML(int)");
    }

    public SQLXML getSQLXML(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getSQLXML(String)");
    }

    public String getNString(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getNString(int)");
    }

    public String getNString(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getNString(String)");
    }

    public Reader getNCharacterStream(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getNCharacterStream(int)");
    }

    public Reader getNCharacterStream(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getNCharacterStream(String)");
    }

    public Reader getCharacterStream(int arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getCharacterStream(int)");
    }

    public Reader getCharacterStream(String arg0) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getCharacterStream(String)");
    }

    public void setBlob(String arg0, Blob arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setBlob(String, Blob)");
    }

    public void setClob(String arg0, Clob arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setClob(String, Clob)");
    }

    public void setAsciiStream(String arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setAsciiStream(String, InputStream, long)");
    }

    public void setBinaryStream(String arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setBinaryStream(String, InputStream, long)");
    }

    public void setCharacterStream(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setCharacterStream(String, Reader, long)");
    }

    public void setAsciiStream(String arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setAsciiStream(String, InputStream)");
    }

    public void setBinaryStream(String arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setBinaryStream(String, InputStream)");
    }

    public void setCharacterStream(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setCharacterStream(String, Reader)");
    }

    public void setNCharacterStream(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setNCharacterStream(String, Reader)");
    }

    public void setClob(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setClob(String, Reader)");
    }

    public void setBlob(String arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setBlob(String, InputStream)");
    }

    public void setNClob(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "setNClob(String, Reader)");
    }

    public <T> T getObject(int arg0, Class<T> arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getObject(int, Class)");
    }

    public <T> T getObject(String arg0, Class<T> arg1) throws SQLException {
        throw Errors.notImplemented(PgCallableStatement.class, "getObject(String, Class)");
    }

    public void setObject(String arg0, Object arg1, SQLType arg2, int arg3) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setObject(String, Object, SQLType, int)");
    }

    public void setObject(String arg0, Object arg1, SQLType arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "setObject(String, Object, SQLType)");
    }

    public void registerOutParameter(int arg0, SQLType arg1) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(int, SQLType)");
    }

    public void registerOutParameter(int arg0, SQLType arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(int, SQLType, int)");
    }

    public void registerOutParameter(int arg0, SQLType arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(int, SQLType, String)");
    }

    public void registerOutParameter(String arg0, SQLType arg1) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(String, SQLType)");
    }

    public void registerOutParameter(String arg0, SQLType arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(String, SQLType, int)");
    }

    public void registerOutParameter(String arg0, SQLType arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgCallableStatement.class, "registerOutParameter(String, SQLType, String)");
    }
}
