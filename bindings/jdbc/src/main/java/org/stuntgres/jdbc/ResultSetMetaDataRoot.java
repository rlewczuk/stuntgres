package org.stuntgres.jdbc;

import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import org.stuntgres.PGResultSetMetaData;

/**
 * Rejects operations not implemented by the result-set metadata chain.
 * Generated from JDK 17.0.13 {@code javap -v} output for {@code java.sql.ResultSetMetaData}
 * and {@code java.sql.Wrapper}.
 */
abstract class ResultSetMetaDataRoot implements ResultSetMetaData, PGResultSetMetaData {

    @Override
    public int getColumnCount() throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getColumnCount()");
    }

    @Override
    public boolean isAutoIncrement(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isAutoIncrement(int)");
    }

    @Override
    public boolean isCaseSensitive(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isCaseSensitive(int)");
    }

    @Override
    public boolean isSearchable(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isSearchable(int)");
    }

    @Override
    public boolean isCurrency(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isCurrency(int)");
    }

    @Override
    public int isNullable(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isNullable(int)");
    }

    @Override
    public boolean isSigned(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isSigned(int)");
    }

    @Override
    public int getColumnDisplaySize(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getColumnDisplaySize(int)");
    }

    @Override
    public String getColumnLabel(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getColumnLabel(int)");
    }

    @Override
    public String getColumnName(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getColumnName(int)");
    }

    @Override
    public String getSchemaName(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getSchemaName(int)");
    }

    @Override
    public int getPrecision(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getPrecision(int)");
    }

    @Override
    public int getScale(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getScale(int)");
    }

    @Override
    public String getTableName(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getTableName(int)");
    }

    @Override
    public String getCatalogName(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getCatalogName(int)");
    }

    @Override
    public int getColumnType(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getColumnType(int)");
    }

    @Override
    public String getColumnTypeName(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getColumnTypeName(int)");
    }

    @Override
    public boolean isReadOnly(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isReadOnly(int)");
    }

    @Override
    public boolean isWritable(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isWritable(int)");
    }

    @Override
    public boolean isDefinitelyWritable(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isDefinitelyWritable(int)");
    }

    @Override
    public String getColumnClassName(int arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "getColumnClassName(int)");
    }

    @Override
    public <T> T unwrap(Class<T> arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "unwrap(Class)");
    }

    @Override
    public boolean isWrapperFor(Class<?> arg0) throws SQLException {
        throw Errors.notImplemented(PgResultSetMetaData.class, "isWrapperFor(Class)");
    }
}
