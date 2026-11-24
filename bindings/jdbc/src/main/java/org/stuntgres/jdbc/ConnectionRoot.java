package org.stuntgres.jdbc;

import java.sql.Array;
import java.sql.Blob;
import java.sql.CallableStatement;
import java.sql.Clob;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.NClob;
import java.sql.PreparedStatement;
import java.sql.SQLClientInfoException;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLWarning;
import java.sql.SQLXML;
import java.sql.Savepoint;
import java.sql.Statement;
import java.sql.Struct;
import java.util.Map;
import java.util.Properties;
import java.util.concurrent.Executor;

/**
 * Rejects operations not implemented by the connection chain.
 * Generated from JDK 17.0.13 {@code javap java.sql.Connection java.sql.Wrapper} output.
 */
abstract class ConnectionRoot implements Connection {

    @Override
    public Statement createStatement() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createStatement()");
    }

    @Override
    public PreparedStatement prepareStatement(String arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareStatement(String)");
    }

    @Override
    public CallableStatement prepareCall(String arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareCall(String)");
    }

    @Override
    public String nativeSQL(String arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "nativeSQL(String)");
    }

    @Override
    public void setAutoCommit(boolean arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setAutoCommit(boolean)");
    }

    @Override
    public boolean getAutoCommit() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getAutoCommit()");
    }

    @Override
    public void commit() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "commit()");
    }

    @Override
    public void rollback() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "rollback()");
    }

    @Override
    public void close() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "close()");
    }

    @Override
    public boolean isClosed() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "isClosed()");
    }

    @Override
    public DatabaseMetaData getMetaData() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getMetaData()");
    }

    @Override
    public void setReadOnly(boolean arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setReadOnly(boolean)");
    }

    @Override
    public boolean isReadOnly() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "isReadOnly()");
    }

    @Override
    public void setCatalog(String arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setCatalog(String)");
    }

    @Override
    public String getCatalog() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getCatalog()");
    }

    @Override
    public void setTransactionIsolation(int arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setTransactionIsolation(int)");
    }

    @Override
    public int getTransactionIsolation() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getTransactionIsolation()");
    }

    @Override
    public SQLWarning getWarnings() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getWarnings()");
    }

    @Override
    public void clearWarnings() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "clearWarnings()");
    }

    @Override
    public Statement createStatement(int arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createStatement(int, int)");
    }

    @Override
    public PreparedStatement prepareStatement(String arg0, int arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareStatement(String, int, int)");
    }

    @Override
    public CallableStatement prepareCall(String arg0, int arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareCall(String, int, int)");
    }

    @Override
    public Map<String, Class<?>> getTypeMap() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getTypeMap()");
    }

    @Override
    public void setTypeMap(Map<String, Class<?>> arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setTypeMap(Map)");
    }

    @Override
    public void setHoldability(int arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setHoldability(int)");
    }

    @Override
    public int getHoldability() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getHoldability()");
    }

    @Override
    public Savepoint setSavepoint() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setSavepoint()");
    }

    @Override
    public Savepoint setSavepoint(String arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setSavepoint(String)");
    }

    @Override
    public void rollback(Savepoint arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "rollback(Savepoint)");
    }

    @Override
    public void releaseSavepoint(Savepoint arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "releaseSavepoint(Savepoint)");
    }

    @Override
    public Statement createStatement(int arg0, int arg1, int arg2) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createStatement(int, int, int)");
    }

    @Override
    public PreparedStatement prepareStatement(String arg0, int arg1, int arg2, int arg3)
            throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareStatement(String, int, int, int)");
    }

    @Override
    public CallableStatement prepareCall(String arg0, int arg1, int arg2, int arg3)
            throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareCall(String, int, int, int)");
    }

    @Override
    public PreparedStatement prepareStatement(String arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareStatement(String, int)");
    }

    @Override
    public PreparedStatement prepareStatement(String arg0, int[] arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareStatement(String, int[])");
    }

    @Override
    public PreparedStatement prepareStatement(String arg0, String[] arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "prepareStatement(String, String[])");
    }

    @Override
    public Clob createClob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createClob()");
    }

    @Override
    public Blob createBlob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createBlob()");
    }

    @Override
    public NClob createNClob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createNClob()");
    }

    @Override
    public SQLXML createSQLXML() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createSQLXML()");
    }

    @Override
    public boolean isValid(int arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "isValid(int)");
    }

    @Override
    public void setClientInfo(String name, String value) throws SQLClientInfoException {
        SQLFeatureNotSupportedException failure =
                Errors.notImplemented(PgConnection.class, "setClientInfo(String, String)");
        throw new SQLClientInfoException(
                failure.getMessage(), failure.getSQLState(), null, failure);
    }

    @Override
    public void setClientInfo(Properties properties) throws SQLClientInfoException {
        SQLFeatureNotSupportedException failure =
                Errors.notImplemented(PgConnection.class, "setClientInfo(Properties)");
        throw new SQLClientInfoException(
                failure.getMessage(), failure.getSQLState(), null, failure);
    }

    @Override
    public String getClientInfo(String arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getClientInfo(String)");
    }

    @Override
    public Properties getClientInfo() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getClientInfo()");
    }

    @Override
    public Array createArrayOf(String arg0, Object[] arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createArrayOf(String, Object[])");
    }

    @Override
    public Struct createStruct(String arg0, Object[] arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createStruct(String, Object[])");
    }

    @Override
    public void setSchema(String arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setSchema(String)");
    }

    @Override
    public String getSchema() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getSchema()");
    }

    @Override
    public void abort(Executor arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "abort(Executor)");
    }

    @Override
    public void setNetworkTimeout(Executor arg0, int arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "setNetworkTimeout(Executor, int)");
    }

    @Override
    public int getNetworkTimeout() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getNetworkTimeout()");
    }

    @Override
    public <T> T unwrap(Class<T> arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "unwrap(Class)");
    }

    @Override
    public boolean isWrapperFor(Class<?> arg0) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "isWrapperFor(Class)");
    }
}
