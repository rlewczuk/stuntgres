package org.stuntgres.jdbc;

import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import org.stuntgres.PGResultSetMetaData;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeTable;

/** Answers result-set metadata from detached descriptors and the shared type table. */
abstract class RsmdBasic implements ResultSetMetaData, PGResultSetMetaData {
    final PgConnection connection;
    final ResultData data;

    RsmdBasic(PgConnection connection, ResultData data) {
        super();
        this.connection = connection;
        this.data = data;
    }

    @Override
    public int getColumnCount() throws SQLException {
        return data.columnCount();
    }

    @Override
    public String getColumnLabel(int column) throws SQLException {
        return data.name(columnOffset(column));
    }

    @Override
    public String getColumnName(int column) throws SQLException {
        return data.name(columnOffset(column));
    }

    @Override
    public int getColumnType(int column) throws SQLException {
        return columnType(column).sqlType();
    }

    @Override
    public String getColumnTypeName(int column) throws SQLException {
        return columnType(column).name();
    }

    @Override
    public String getColumnClassName(int column) throws SQLException {
        return columnType(column).className();
    }

    @Override
    public int getPrecision(int column) throws SQLException {
        int offset = columnOffset(column);
        return TypeTable.precision(data.typeOid(offset), data.typeModifier(offset));
    }

    @Override
    public int getScale(int column) throws SQLException {
        int offset = columnOffset(column);
        return TypeTable.scale(data.typeOid(offset), data.typeModifier(offset));
    }

    @Override
    public int getColumnDisplaySize(int column) throws SQLException {
        int offset = columnOffset(column);
        return TypeTable.displaySize(data.typeOid(offset), data.typeModifier(offset));
    }

    @Override
    public boolean isSigned(int column) throws SQLException {
        return TypeTable.isSigned(data.typeOid(columnOffset(column)));
    }

    @Override
    public boolean isCaseSensitive(int column) throws SQLException {
        return TypeTable.isCaseSensitive(data.typeOid(columnOffset(column)));
    }

    @Override
    public boolean isCurrency(int column) throws SQLException {
        return data.typeOid(columnOffset(column)) == Oid.MONEY;
    }

    @Override
    public boolean isSearchable(int column) throws SQLException {
        columnOffset(column);
        return true;
    }

    @Override
    public boolean isReadOnly(int column) throws SQLException {
        columnOffset(column);
        return false;
    }

    @Override
    public boolean isWritable(int column) throws SQLException {
        columnOffset(column);
        return true;
    }

    @Override
    public boolean isDefinitelyWritable(int column) throws SQLException {
        columnOffset(column);
        return false;
    }

    @Override
    public String getCatalogName(int column) throws SQLException {
        columnOffset(column);
        return "";
    }

    @Override
    public String getSchemaName(int column) throws SQLException {
        columnOffset(column);
        return "";
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        if (iface.isInstance(this)) {
            return iface.cast(this);
        }
        throw Errors.cannotUnwrap(iface);
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) throws SQLException {
        return iface.isInstance(this);
    }

    private int columnOffset(int column) throws SQLException {
        int count = data.columnCount();
        if (column < 1 || column > count) {
            throw Errors.columnIndex(column, count);
        }
        return column - 1;
    }

    private PgType columnType(int column) throws SQLException {
        int oid = data.typeOid(columnOffset(column));
        // TypeTable may reach the connection's mutable catalog cache on a miss.
        connection.lock.lock();
        try {
            return TypeTable.find(oid, connection.typeLookup());
        } finally {
            connection.lock.unlock();
        }
    }
}
