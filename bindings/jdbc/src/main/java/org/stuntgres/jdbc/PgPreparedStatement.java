package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.Reader;
import java.net.URL;
import java.sql.NClob;
import java.sql.PreparedStatement;
import java.sql.Ref;
import java.sql.RowId;
import java.sql.SQLException;
import java.sql.SQLType;

/** Stuntgres implementation of a JDBC prepared statement. */
public class PgPreparedStatement extends PsFeatures implements PreparedStatement {
    PgPreparedStatement(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }

    @Override
    public void setRef(int arg0, Ref arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setRef(int, Ref)");
    }

    @Override
    public void setURL(int arg0, URL arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setURL(int, URL)");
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
    public void setNClob(int arg0, Reader arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNClob(int, Reader, long)");
    }

    @Override
    public void setAsciiStream(int arg0, InputStream arg1, long arg2) throws SQLException {
        throw Errors.notImplemented(
                PgPreparedStatement.class, "setAsciiStream(int, InputStream, long)");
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
    public void setNCharacterStream(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setNCharacterStream(int, Reader)");
    }

    @Override
    public void setClob(int arg0, Reader arg1) throws SQLException {
        throw Errors.notImplemented(PgPreparedStatement.class, "setClob(int, Reader)");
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
}
