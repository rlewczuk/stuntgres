package org.stuntgres.jdbc;

import java.sql.Array;
import java.sql.Date;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import java.sql.Types;
import java.util.Calendar;
import java.util.Map;
import org.stuntgres.core.CallEscape;
import org.stuntgres.core.DateTimeGetters;
import org.stuntgres.core.Oid;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The date, object and array views of a call's OUT row, following design section 3.3.
 * The Calendar forms re-parse the stored value's text in the calendar's zone, as pgjdbc does.
 */
abstract class CallObjectGetters extends CallBasicGetters {
    CallObjectGetters(PgConnection connection, CallEscape call, int type, int concurrency,
            int holdability) throws SQLException {
        super(connection, call, type, concurrency, holdability);
    }

    @Override
    public Date getDate(int parameterIndex) throws SQLException {
        return (Date) outValue(parameterIndex, Types.DATE, "Date");
    }

    @Override
    public Time getTime(int parameterIndex) throws SQLException {
        return (Time) outValue(parameterIndex, Types.TIME, "Time");
    }

    @Override
    public Timestamp getTimestamp(int parameterIndex) throws SQLException {
        return (Timestamp) outValue(parameterIndex, Types.TIMESTAMP, "Timestamp");
    }

    @Override
    public Date getDate(int parameterIndex, Calendar calendar) throws SQLException {
        connection.lock.lock();
        try {
            Object value = outValue(parameterIndex, Types.DATE, "Date");
            return value == null ? null
                    : DateTimeGetters.getDate(value.toString(), calendar, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Time getTime(int parameterIndex, Calendar calendar) throws SQLException {
        connection.lock.lock();
        try {
            Object value = outValue(parameterIndex, Types.TIME, "Time");
            return value == null ? null
                    : DateTimeGetters.getTime(value.toString(), calendar, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Timestamp getTimestamp(int parameterIndex, Calendar calendar) throws SQLException {
        connection.lock.lock();
        try {
            Object value = outValue(parameterIndex, Types.TIMESTAMP, "Timestamp");
            return value == null ? null
                    : DateTimeGetters.getTimestamp(value.toString(), Oid.TIMESTAMP,
                            calendar, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Object getObject(int parameterIndex, Map<String, Class<?>> map)
            throws SQLException {
        if (map != null && !map.isEmpty()) {
            throw new SQLFeatureNotSupportedException("Custom type maps are not supported.",
                    PSQLState.NOT_IMPLEMENTED.getState());
        }
        return getObject(parameterIndex);
    }

    @Override
    public <T> T getObject(int parameterIndex, Class<T> type) throws SQLException {
        if (type != ResultSet.class) {
            throw new PSQLException("Unsupported type conversion to " + type + ".",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
        return type.cast(getObject(parameterIndex));
    }

    @Override
    public Array getArray(int parameterIndex) throws SQLException {
        return (Array) outValue(parameterIndex, Types.ARRAY, "Array");
    }

    @Override
    public SQLXML getSQLXML(int parameterIndex) throws SQLException {
        return (SQLXML) outValue(parameterIndex, Types.SQLXML, "SQLXML");
    }
}