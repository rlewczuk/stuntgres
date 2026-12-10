package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.Reader;
import java.net.URL;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.NClob;
import java.sql.Ref;
import java.sql.ResultSet;
import java.sql.RowId;
import java.sql.SQLException;
import java.sql.SQLType;

/** Stuntgres implementation of a JDBC result set. */
public final class PgResultSet extends RsUpdatable implements ResultSet {
    PgResultSet(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public Ref getRef(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getRef(int)");
    }

    @Override
    public Ref getRef(String arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSet.class, "getRef(String)");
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
}
