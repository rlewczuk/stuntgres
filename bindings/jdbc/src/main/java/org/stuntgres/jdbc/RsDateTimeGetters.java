package org.stuntgres.jdbc;

import java.sql.Date;
import java.sql.SQLException;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.Calendar;
import org.stuntgres.core.DateTimeGetters;

/** Date, time and timestamp views of a result cell. */
abstract class RsDateTimeGetters extends RsNumberGetters {
    RsDateTimeGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public Date getDate(int columnIndex) throws SQLException {
        return getDate(columnIndex, null);
    }

    @Override
    public Date getDate(String columnLabel) throws SQLException {
        return getDate(findColumn(columnLabel));
    }

    @Override
    public Date getDate(int columnIndex, Calendar calendar) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null : DateTimeGetters.getDate(value, calendar, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Date getDate(String columnLabel, Calendar calendar) throws SQLException {
        return getDate(findColumn(columnLabel), calendar);
    }

    @Override
    public Time getTime(int columnIndex) throws SQLException {
        return getTime(columnIndex, null);
    }

    @Override
    public Time getTime(String columnLabel) throws SQLException {
        return getTime(findColumn(columnLabel));
    }

    @Override
    public Time getTime(int columnIndex, Calendar calendar) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null : DateTimeGetters.getTime(value, calendar, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Time getTime(String columnLabel, Calendar calendar) throws SQLException {
        return getTime(findColumn(columnLabel), calendar);
    }

    @Override
    public Timestamp getTimestamp(int columnIndex) throws SQLException {
        return getTimestamp(columnIndex, null);
    }

    @Override
    public Timestamp getTimestamp(String columnLabel) throws SQLException {
        return getTimestamp(findColumn(columnLabel));
    }

    @Override
    public Timestamp getTimestamp(int columnIndex, Calendar calendar) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null
                    : DateTimeGetters.getTimestamp(value, oid(columnIndex), calendar, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Timestamp getTimestamp(String columnLabel, Calendar calendar) throws SQLException {
        return getTimestamp(findColumn(columnLabel), calendar);
    }
}
