package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.sql.Statement;

/**
 * Rejects operations not implemented by the statement chain.
 * Generated from JDK 17.0.13 {@code javap java.sql.Statement java.sql.Wrapper} output.
 */
abstract class StatementRoot implements Statement {

    @Override
    public ResultSet executeQuery(String arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeQuery(String)");
    }

    @Override
    public int executeUpdate(String arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeUpdate(String)");
    }

    @Override
    public void close() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "close()");
    }

    @Override
    public int getMaxFieldSize() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getMaxFieldSize()");
    }

    @Override
    public void setMaxFieldSize(int arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setMaxFieldSize(int)");
    }

    @Override
    public int getMaxRows() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getMaxRows()");
    }

    @Override
    public void setMaxRows(int arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setMaxRows(int)");
    }

    @Override
    public void setEscapeProcessing(boolean arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setEscapeProcessing(boolean)");
    }

    @Override
    public int getQueryTimeout() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getQueryTimeout()");
    }

    @Override
    public void setQueryTimeout(int arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setQueryTimeout(int)");
    }

    @Override
    public void cancel() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "cancel()");
    }

    @Override
    public SQLWarning getWarnings() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getWarnings()");
    }

    @Override
    public void clearWarnings() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "clearWarnings()");
    }

    @Override
    public void setCursorName(String arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setCursorName(String)");
    }

    @Override
    public boolean execute(String arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "execute(String)");
    }

    @Override
    public ResultSet getResultSet() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getResultSet()");
    }

    @Override
    public int getUpdateCount() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getUpdateCount()");
    }

    @Override
    public boolean getMoreResults() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getMoreResults()");
    }

    @Override
    public void setFetchDirection(int arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setFetchDirection(int)");
    }

    @Override
    public int getFetchDirection() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getFetchDirection()");
    }

    @Override
    public void setFetchSize(int arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setFetchSize(int)");
    }

    @Override
    public int getFetchSize() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getFetchSize()");
    }

    @Override
    public int getResultSetConcurrency() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getResultSetConcurrency()");
    }

    @Override
    public int getResultSetType() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getResultSetType()");
    }

    @Override
    public void addBatch(String arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "addBatch(String)");
    }

    @Override
    public void clearBatch() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "clearBatch()");
    }

    @Override
    public int[] executeBatch() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeBatch()");
    }

    @Override
    public Connection getConnection() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getConnection()");
    }

    @Override
    public boolean getMoreResults(int arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getMoreResults(int)");
    }

    @Override
    public ResultSet getGeneratedKeys() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getGeneratedKeys()");
    }

    @Override
    public int executeUpdate(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeUpdate(String, int)");
    }

    @Override
    public int executeUpdate(String arg0, int[] arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeUpdate(String, int[])");
    }

    @Override
    public int executeUpdate(String arg0, String[] arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeUpdate(String, String[])");
    }

    @Override
    public boolean execute(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "execute(String, int)");
    }

    @Override
    public boolean execute(String arg0, int[] arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "execute(String, int[])");
    }

    @Override
    public boolean execute(String arg0, String[] arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "execute(String, String[])");
    }

    @Override
    public int getResultSetHoldability() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getResultSetHoldability()");
    }

    @Override
    public boolean isClosed() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "isClosed()");
    }

    @Override
    public void setPoolable(boolean arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setPoolable(boolean)");
    }

    @Override
    public boolean isPoolable() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "isPoolable()");
    }

    @Override
    public void closeOnCompletion() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "closeOnCompletion()");
    }

    @Override
    public boolean isCloseOnCompletion() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "isCloseOnCompletion()");
    }

    @Override
    public long getLargeUpdateCount() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getLargeUpdateCount()");
    }

    @Override
    public void setLargeMaxRows(long arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setLargeMaxRows(long)");
    }

    @Override
    public long getLargeMaxRows() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getLargeMaxRows()");
    }

    @Override
    public long[] executeLargeBatch() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeLargeBatch()");
    }

    @Override
    public long executeLargeUpdate(String arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeLargeUpdate(String)");
    }

    @Override
    public long executeLargeUpdate(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeLargeUpdate(String, int)");
    }

    @Override
    public long executeLargeUpdate(String arg0, int[] arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeLargeUpdate(String, int[])");
    }

    @Override
    public long executeLargeUpdate(String arg0, String[] arg1) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "executeLargeUpdate(String, String[])");
    }

    @Override
    public <T> T unwrap(Class<T> arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "unwrap(Class)");
    }

    @Override
    public boolean isWrapperFor(Class<?> arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "isWrapperFor(Class)");
    }
}
