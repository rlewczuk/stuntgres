package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.SQLXML;
import java.sql.Types;
import org.stuntgres.core.PgType;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** The SQLXML view of a result cell (design 6.3). */
abstract class RsXml extends RsLobs {
    RsXml(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public SQLXML getSQLXML(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null : new PgSQLXML(connection, value);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public SQLXML getSQLXML(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getSQLXML(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock.
    @Override
    Object featureObject(int columnIndex, PgType type) throws SQLException {
        if (type.sqlType() != Types.SQLXML) {
            return super.featureObject(columnIndex, type);
        }
        return getSQLXML(columnIndex);
    }

    @Override
    public <T> T getObject(int columnIndex, Class<T> type) throws SQLException {
        if (type != SQLXML.class) {
            return super.getObject(columnIndex, type);
        }
        connection.lock.lock();
        try {
            text(columnIndex);
            PgType column = pgType(columnIndex);
            String name = column == null ? "unknown" : column.name();
            int sqlType = column == null ? Types.OTHER : column.sqlType();
            if (sqlType != Types.SQLXML) {
                throw new PSQLException("A column of type " + name + " cannot be read as "
                        + type.getName() + ".", PSQLState.INVALID_PARAMETER_VALUE);
            }
            return type.cast(getSQLXML(columnIndex));
        } finally {
            connection.lock.unlock();
        }
    }
}