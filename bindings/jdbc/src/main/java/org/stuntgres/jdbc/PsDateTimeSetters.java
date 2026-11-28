package org.stuntgres.jdbc;

import java.sql.Date;
import java.sql.SQLException;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.Calendar;
import org.stuntgres.core.DateTimeSetters;

/** The PreparedStatement setters whose conversions are those of DateTimeSetters (CORE 9.2). */
abstract class PsDateTimeSetters extends PsBasicSetters {
    PsDateTimeSetters(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }

    @Override
    public void setDate(int parameterIndex, Date x) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setDate(x, null, context()));
    }

    @Override
    public void setDate(int parameterIndex, Date x, Calendar cal) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setDate(x, cal, context()));
    }

    @Override
    public void setTime(int parameterIndex, Time x) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTime(x, null, context()));
    }

    @Override
    public void setTime(int parameterIndex, Time x, Calendar cal) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTime(x, cal, context()));
    }

    @Override
    public void setTimestamp(int parameterIndex, Timestamp x) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTimestamp(x, null, context()));
    }

    @Override
    public void setTimestamp(int parameterIndex, Timestamp x, Calendar cal)
            throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTimestamp(x, cal, context()));
    }
}
