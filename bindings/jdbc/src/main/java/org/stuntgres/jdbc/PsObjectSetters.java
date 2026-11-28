package org.stuntgres.jdbc;

import java.sql.Array;
import java.sql.SQLException;
import java.sql.Types;
import org.stuntgres.core.BasicSetters;
import org.stuntgres.core.ObjectSetters;

/** The PreparedStatement setters whose conversions are those of ObjectSetters (CORE 9.2). */
abstract class PsObjectSetters extends PsStreamSetters {
    PsObjectSetters(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }

    @Override
    public void setObject(int parameterIndex, Object x) throws SQLException {
        bind(parameterIndex, ObjectSetters.setObject(x, context()));
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType) throws SQLException {
        bind(parameterIndex, ObjectSetters.setObject(x, targetSqlType, -1, context()));
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType, int scale)
            throws SQLException {
        bind(parameterIndex, ObjectSetters.setObject(x, targetSqlType, scale, context()));
    }

    @Override
    public void setArray(int parameterIndex, Array x) throws SQLException {
        bind(parameterIndex, x == null ? BasicSetters.setNull(Types.ARRAY, context())
                : ObjectSetters.setObject(x, context()));
    }
}