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
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.RowId;
import java.sql.SQLException;
import java.sql.SQLType;
import java.sql.SQLWarning;
import java.sql.SQLXML;
import java.sql.Statement;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.Calendar;
import java.util.Map;

/**
 * Rejects operations not implemented by the result-set chain.
 * Generated from JDK 17.0.13 {@code javap -v} output for {@code java.sql.ResultSet}
 * and {@code java.sql.Wrapper}.
 */
abstract class ResultSetRoot implements ResultSet {

    @Override
    public boolean next() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "next()");
    }

    @Override
    public void close() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "close()");
    }

    @Override
    public boolean wasNull() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "wasNull()");
    }

    @Override
    public String getString(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getString(int)");
    }

    @Override
    public boolean getBoolean(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBoolean(int)");
    }

    @Override
    public byte getByte(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getByte(int)");
    }

    @Override
    public short getShort(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getShort(int)");
    }

    @Override
    public int getInt(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getInt(int)");
    }

    @Override
    public long getLong(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getLong(int)");
    }

    @Override
    public float getFloat(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getFloat(int)");
    }

    @Override
    public double getDouble(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getDouble(int)");
    }

    @Override
    @Deprecated
    public BigDecimal getBigDecimal(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBigDecimal(int, int)");
    }

    @Override
    public byte[] getBytes(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBytes(int)");
    }

    @Override
    public Date getDate(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getDate(int)");
    }

    @Override
    public Time getTime(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTime(int)");
    }

    @Override
    public Timestamp getTimestamp(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTimestamp(int)");
    }

    @Override
    public InputStream getAsciiStream(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getAsciiStream(int)");
    }

    @Override
    @Deprecated
    public InputStream getUnicodeStream(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getUnicodeStream(int)");
    }

    @Override
    public InputStream getBinaryStream(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBinaryStream(int)");
    }

    @Override
    public String getString(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getString(String)");
    }

    @Override
    public boolean getBoolean(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBoolean(String)");
    }

    @Override
    public byte getByte(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getByte(String)");
    }

    @Override
    public short getShort(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getShort(String)");
    }

    @Override
    public int getInt(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getInt(String)");
    }

    @Override
    public long getLong(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getLong(String)");
    }

    @Override
    public float getFloat(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getFloat(String)");
    }

    @Override
    public double getDouble(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getDouble(String)");
    }

    @Override
    @Deprecated
    public BigDecimal getBigDecimal(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBigDecimal(String, int)");
    }

    @Override
    public byte[] getBytes(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBytes(String)");
    }

    @Override
    public Date getDate(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getDate(String)");
    }

    @Override
    public Time getTime(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTime(String)");
    }

    @Override
    public Timestamp getTimestamp(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTimestamp(String)");
    }

    @Override
    public InputStream getAsciiStream(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getAsciiStream(String)");
    }

    @Override
    @Deprecated
    public InputStream getUnicodeStream(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getUnicodeStream(String)");
    }

    @Override
    public InputStream getBinaryStream(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBinaryStream(String)");
    }

    @Override
    public SQLWarning getWarnings() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getWarnings()");
    }

    @Override
    public void clearWarnings() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "clearWarnings()");
    }

    @Override
    public String getCursorName() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getCursorName()");
    }

    @Override
    public ResultSetMetaData getMetaData() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getMetaData()");
    }

    @Override
    public Object getObject(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getObject(int)");
    }

    @Override
    public Object getObject(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getObject(String)");
    }

    @Override
    public int findColumn(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "findColumn(String)");
    }

    @Override
    public Reader getCharacterStream(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getCharacterStream(int)");
    }

    @Override
    public Reader getCharacterStream(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getCharacterStream(String)");
    }

    @Override
    public BigDecimal getBigDecimal(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBigDecimal(int)");
    }

    @Override
    public BigDecimal getBigDecimal(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBigDecimal(String)");
    }

    @Override
    public boolean isBeforeFirst() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "isBeforeFirst()");
    }

    @Override
    public boolean isAfterLast() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "isAfterLast()");
    }

    @Override
    public boolean isFirst() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "isFirst()");
    }

    @Override
    public boolean isLast() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "isLast()");
    }

    @Override
    public void beforeFirst() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "beforeFirst()");
    }

    @Override
    public void afterLast() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "afterLast()");
    }

    @Override
    public boolean first() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "first()");
    }

    @Override
    public boolean last() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "last()");
    }

    @Override
    public int getRow() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getRow()");
    }

    @Override
    public boolean absolute(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "absolute(int)");
    }

    @Override
    public boolean relative(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "relative(int)");
    }

    @Override
    public boolean previous() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "previous()");
    }

    @Override
    public void setFetchDirection(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "setFetchDirection(int)");
    }

    @Override
    public int getFetchDirection() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getFetchDirection()");
    }

    @Override
    public void setFetchSize(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "setFetchSize(int)");
    }

    @Override
    public int getFetchSize() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getFetchSize()");
    }

    @Override
    public int getType() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getType()");
    }

    @Override
    public int getConcurrency() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getConcurrency()");
    }

    @Override
    public boolean rowUpdated() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "rowUpdated()");
    }

    @Override
    public boolean rowInserted() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "rowInserted()");
    }

    @Override
    public boolean rowDeleted() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "rowDeleted()");
    }

    @Override
    public void updateNull(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNull(int)");
    }

    @Override
    public void updateBoolean(int arg0, boolean arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBoolean(int, boolean)");
    }

    @Override
    public void updateByte(int arg0, byte arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateByte(int, byte)");
    }

    @Override
    public void updateShort(int arg0, short arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateShort(int, short)");
    }

    @Override
    public void updateInt(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateInt(int, int)");
    }

    @Override
    public void updateLong(int arg0, long arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateLong(int, long)");
    }

    @Override
    public void updateFloat(int arg0, float arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateFloat(int, float)");
    }

    @Override
    public void updateDouble(int arg0, double arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateDouble(int, double)");
    }

    @Override
    public void updateBigDecimal(int arg0, BigDecimal arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBigDecimal(int, BigDecimal)");
    }

    @Override
    public void updateString(int arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateString(int, String)");
    }

    @Override
    public void updateBytes(int arg0, byte[] arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBytes(int, byte[])");
    }

    @Override
    public void updateDate(int arg0, Date arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateDate(int, Date)");
    }

    @Override
    public void updateTime(int arg0, Time arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateTime(int, Time)");
    }

    @Override
    public void updateTimestamp(int arg0, Timestamp arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateTimestamp(int, Timestamp)");
    }

    @Override
    public void updateAsciiStream(int arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateAsciiStream(int, InputStream, int)");
    }

    @Override
    public void updateBinaryStream(int arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBinaryStream(int, InputStream, int)");
    }

    @Override
    public void updateCharacterStream(int arg0, Reader arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateCharacterStream(int, Reader, int)");
    }

    @Override
    public void updateObject(int arg0, Object arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateObject(int, Object, int)");
    }

    @Override
    public void updateObject(int arg0, Object arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateObject(int, Object)");
    }

    @Override
    public void updateNull(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNull(String)");
    }

    @Override
    public void updateBoolean(String arg0, boolean arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBoolean(String, boolean)");
    }

    @Override
    public void updateByte(String arg0, byte arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateByte(String, byte)");
    }

    @Override
    public void updateShort(String arg0, short arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateShort(String, short)");
    }

    @Override
    public void updateInt(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateInt(String, int)");
    }

    @Override
    public void updateLong(String arg0, long arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateLong(String, long)");
    }

    @Override
    public void updateFloat(String arg0, float arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateFloat(String, float)");
    }

    @Override
    public void updateDouble(String arg0, double arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateDouble(String, double)");
    }

    @Override
    public void updateBigDecimal(String arg0, BigDecimal arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBigDecimal(String, BigDecimal)");
    }

    @Override
    public void updateString(String arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateString(String, String)");
    }

    @Override
    public void updateBytes(String arg0, byte[] arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBytes(String, byte[])");
    }

    @Override
    public void updateDate(String arg0, Date arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateDate(String, Date)");
    }

    @Override
    public void updateTime(String arg0, Time arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateTime(String, Time)");
    }

    @Override
    public void updateTimestamp(String arg0, Timestamp arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateTimestamp(String, Timestamp)");
    }

    @Override
    public void updateAsciiStream(String arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateAsciiStream(String, InputStream, int)");
    }

    @Override
    public void updateBinaryStream(String arg0, InputStream arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateBinaryStream(String, InputStream, int)");
    }

    @Override
    public void updateCharacterStream(String arg0, Reader arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateCharacterStream(String, Reader, int)");
    }

    @Override
    public void updateObject(String arg0, Object arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateObject(String, Object, int)");
    }

    @Override
    public void updateObject(String arg0, Object arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateObject(String, Object)");
    }

    @Override
    public void insertRow() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "insertRow()");
    }

    @Override
    public void updateRow() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateRow()");
    }

    @Override
    public void deleteRow() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "deleteRow()");
    }

    @Override
    public void refreshRow() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "refreshRow()");
    }

    @Override
    public void cancelRowUpdates() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "cancelRowUpdates()");
    }

    @Override
    public void moveToInsertRow() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "moveToInsertRow()");
    }

    @Override
    public void moveToCurrentRow() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "moveToCurrentRow()");
    }

    @Override
    public Statement getStatement() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getStatement()");
    }

    @Override
    public Object getObject(int arg0, Map<String, Class<?>> arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getObject(int, Map)");
    }

    @Override
    public Ref getRef(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getRef(int)");
    }

    @Override
    public Blob getBlob(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBlob(int)");
    }

    @Override
    public Clob getClob(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getClob(int)");
    }

    @Override
    public Array getArray(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getArray(int)");
    }

    @Override
    public Object getObject(String arg0, Map<String, Class<?>> arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getObject(String, Map)");
    }

    @Override
    public Ref getRef(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getRef(String)");
    }

    @Override
    public Blob getBlob(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getBlob(String)");
    }

    @Override
    public Clob getClob(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getClob(String)");
    }

    @Override
    public Array getArray(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getArray(String)");
    }

    @Override
    public Date getDate(int arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getDate(int, Calendar)");
    }

    @Override
    public Date getDate(String arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getDate(String, Calendar)");
    }

    @Override
    public Time getTime(int arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTime(int, Calendar)");
    }

    @Override
    public Time getTime(String arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTime(String, Calendar)");
    }

    @Override
    public Timestamp getTimestamp(int arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTimestamp(int, Calendar)");
    }

    @Override
    public Timestamp getTimestamp(String arg0, Calendar arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getTimestamp(String, Calendar)");
    }

    @Override
    public URL getURL(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getURL(int)");
    }

    @Override
    public URL getURL(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getURL(String)");
    }

    @Override
    public void updateRef(int arg0, Ref arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateRef(int, Ref)");
    }

    @Override
    public void updateRef(String arg0, Ref arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateRef(String, Ref)");
    }

    @Override
    public void updateBlob(int arg0, Blob arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBlob(int, Blob)");
    }

    @Override
    public void updateBlob(String arg0, Blob arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBlob(String, Blob)");
    }

    @Override
    public void updateClob(int arg0, Clob arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateClob(int, Clob)");
    }

    @Override
    public void updateClob(String arg0, Clob arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateClob(String, Clob)");
    }

    @Override
    public void updateArray(int arg0, Array arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateArray(int, Array)");
    }

    @Override
    public void updateArray(String arg0, Array arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateArray(String, Array)");
    }

    @Override
    public RowId getRowId(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getRowId(int)");
    }

    @Override
    public RowId getRowId(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getRowId(String)");
    }

    @Override
    public void updateRowId(int arg0, RowId arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateRowId(int, RowId)");
    }

    @Override
    public void updateRowId(String arg0, RowId arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateRowId(String, RowId)");
    }

    @Override
    public int getHoldability() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getHoldability()");
    }

    @Override
    public boolean isClosed() throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "isClosed()");
    }

    @Override
    public void updateNString(int arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNString(int, String)");
    }

    @Override
    public void updateNString(String arg0, String arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNString(String, String)");
    }

    @Override
    public void updateNClob(int arg0, NClob arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNClob(int, NClob)");
    }

    @Override
    public void updateNClob(String arg0, NClob arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNClob(String, NClob)");
    }

    @Override
    public NClob getNClob(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getNClob(int)");
    }

    @Override
    public NClob getNClob(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getNClob(String)");
    }

    @Override
    public SQLXML getSQLXML(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getSQLXML(int)");
    }

    @Override
    public SQLXML getSQLXML(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getSQLXML(String)");
    }

    @Override
    public void updateSQLXML(int arg0, SQLXML arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateSQLXML(int, SQLXML)");
    }

    @Override
    public void updateSQLXML(String arg0, SQLXML arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateSQLXML(String, SQLXML)");
    }

    @Override
    public String getNString(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getNString(int)");
    }

    @Override
    public String getNString(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getNString(String)");
    }

    @Override
    public Reader getNCharacterStream(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getNCharacterStream(int)");
    }

    @Override
    public Reader getNCharacterStream(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getNCharacterStream(String)");
    }

    @Override
    public void updateNCharacterStream(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNCharacterStream(int, Reader, long)");
    }

    @Override
    public void updateNCharacterStream(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateNCharacterStream(String, Reader, long)");
    }

    @Override
    public void updateAsciiStream(int arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateAsciiStream(int, InputStream, long)");
    }

    @Override
    public void updateBinaryStream(int arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateBinaryStream(int, InputStream, long)");
    }

    @Override
    public void updateCharacterStream(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateCharacterStream(int, Reader, long)");
    }

    @Override
    public void updateAsciiStream(String arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateAsciiStream(String, InputStream, long)");
    }

    @Override
    public void updateBinaryStream(String arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateBinaryStream(String, InputStream, long)");
    }

    @Override
    public void updateCharacterStream(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateCharacterStream(String, Reader, long)");
    }

    @Override
    public void updateBlob(int arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBlob(int, InputStream, long)");
    }

    @Override
    public void updateBlob(String arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBlob(String, InputStream, long)");
    }

    @Override
    public void updateClob(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateClob(int, Reader, long)");
    }

    @Override
    public void updateClob(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateClob(String, Reader, long)");
    }

    @Override
    public void updateNClob(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNClob(int, Reader, long)");
    }

    @Override
    public void updateNClob(String arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNClob(String, Reader, long)");
    }

    @Override
    public void updateNCharacterStream(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNCharacterStream(int, Reader)");
    }

    @Override
    public void updateNCharacterStream(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNCharacterStream(String, Reader)");
    }

    @Override
    public void updateAsciiStream(int arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateAsciiStream(int, InputStream)");
    }

    @Override
    public void updateBinaryStream(int arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBinaryStream(int, InputStream)");
    }

    @Override
    public void updateCharacterStream(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateCharacterStream(int, Reader)");
    }

    @Override
    public void updateAsciiStream(String arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateAsciiStream(String, InputStream)");
    }

    @Override
    public void updateBinaryStream(String arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBinaryStream(String, InputStream)");
    }

    @Override
    public void updateCharacterStream(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateCharacterStream(String, Reader)");
    }

    @Override
    public void updateBlob(int arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBlob(int, InputStream)");
    }

    @Override
    public void updateBlob(String arg0, InputStream arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateBlob(String, InputStream)");
    }

    @Override
    public void updateClob(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateClob(int, Reader)");
    }

    @Override
    public void updateClob(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateClob(String, Reader)");
    }

    @Override
    public void updateNClob(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNClob(int, Reader)");
    }

    @Override
    public void updateNClob(String arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateNClob(String, Reader)");
    }

    @Override
    public <T> T getObject(int arg0, Class<T> arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getObject(int, Class)");
    }

    @Override
    public <T> T getObject(String arg0, Class<T> arg1) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getObject(String, Class)");
    }

    @Override
    public void updateObject(int arg0, Object arg1, SQLType arg2, int arg3) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateObject(int, Object, SQLType, int)");
    }

    @Override
    public void updateObject(String arg0, Object arg1, SQLType arg2, int arg3) throws SQLException {
        throw Errors.notImplemented(
                PgResultSet.class, "updateObject(String, Object, SQLType, int)");
    }

    @Override
    public void updateObject(int arg0, Object arg1, SQLType arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateObject(int, Object, SQLType)");
    }

    @Override
    public void updateObject(String arg0, Object arg1, SQLType arg2) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "updateObject(String, Object, SQLType)");
    }

    @Override
    public <T> T unwrap(Class<T> arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "unwrap(Class)");
    }

    @Override
    public boolean isWrapperFor(Class<?> arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "isWrapperFor(Class)");
    }
}
