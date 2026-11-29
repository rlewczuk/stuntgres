package org.stuntgres.jdbc;

import java.sql.Blob;
import java.sql.Clob;
import java.sql.NClob;
import java.sql.SQLException;
import java.sql.Types;
import org.stuntgres.core.PgType;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Blob and Clob views of a result cell (design 5.5). */
abstract class RsLobs extends RsReadOnlyUpdates {
    RsLobs(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public Blob getBlob(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            if (text(columnIndex) == null) {
                return null;
            }
            return new PgBlob(connection, getLong(columnIndex));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Blob getBlob(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getBlob(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Clob getClob(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            if (text(columnIndex) == null) {
                return null;
            }
            return new PgClob(connection, getLong(columnIndex));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Clob getClob(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getClob(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public <T> T getObject(int columnIndex, Class<T> type) throws SQLException {
        if (type != Blob.class && type != Clob.class && type != NClob.class) {
            return super.getObject(columnIndex, type);
        }
        connection.lock.lock();
        try {
            text(columnIndex);
            PgType column = pgType(columnIndex);
            String name = column == null ? "unknown" : column.name();
            int sqlType = column == null ? Types.OTHER : column.sqlType();
            boolean admitted;
            if (type == Blob.class) {
                admitted = sqlType == Types.BLOB || sqlType == Types.BINARY
                        || sqlType == Types.BIGINT;
            } else if (type == Clob.class) {
                admitted = sqlType == Types.CLOB || sqlType == Types.BIGINT;
            } else {
                admitted = false;
            }
            if (!admitted) {
                throw new PSQLException("A column of type " + name + " cannot be read as "
                        + type.getName() + ".", PSQLState.INVALID_PARAMETER_VALUE);
            }
            return type.cast(type == Blob.class ? getBlob(columnIndex) : getClob(columnIndex));
        } finally {
            connection.lock.unlock();
        }
    }
}