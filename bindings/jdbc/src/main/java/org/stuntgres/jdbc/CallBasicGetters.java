package org.stuntgres.jdbc;

import java.math.BigDecimal;
import java.sql.SQLException;
import java.sql.Types;
import org.stuntgres.core.CallEscape;

/**
 * Reads the basic typed OUT values of a callable statement's result row. Each getter
 * compares the checked type of the slot with the getter type in design section 3.3 and
 * returns the stored object cast to the JDBC type, or the section's null default.
 */
abstract class CallBasicGetters extends CallCore {
    CallBasicGetters(PgConnection connection, CallEscape call, int type, int concurrency,
            int holdability) throws SQLException {
        super(connection, call, type, concurrency, holdability);
    }

    @Override
    public String getString(int parameterIndex) throws SQLException {
        return (String) outValue(parameterIndex, Types.VARCHAR, "String");
    }

    @Override
    public boolean getBoolean(int parameterIndex) throws SQLException {
        Boolean value = (Boolean) outValue(parameterIndex, Types.BIT, "Boolean");
        return value != null && value.booleanValue();
    }

    @Override
    public byte getByte(int parameterIndex) throws SQLException {
        Integer value = (Integer) outValue(parameterIndex, Types.SMALLINT, "Byte");
        return value == null ? (byte) 0 : value.byteValue();
    }

    @Override
    public short getShort(int parameterIndex) throws SQLException {
        Integer value = (Integer) outValue(parameterIndex, Types.SMALLINT, "Short");
        return value == null ? (short) 0 : value.shortValue();
    }

    @Override
    public int getInt(int parameterIndex) throws SQLException {
        Integer value = (Integer) outValue(parameterIndex, Types.INTEGER, "Int");
        return value == null ? 0 : value.intValue();
    }

    @Override
    public long getLong(int parameterIndex) throws SQLException {
        Long value = (Long) outValue(parameterIndex, Types.BIGINT, "Long");
        return value == null ? 0L : value.longValue();
    }

    @Override
    public float getFloat(int parameterIndex) throws SQLException {
        Float value = (Float) outValue(parameterIndex, Types.REAL, "Float");
        return value == null ? 0f : value.floatValue();
    }

    @Override
    public double getDouble(int parameterIndex) throws SQLException {
        Double value = (Double) outValue(parameterIndex, Types.DOUBLE, "Double");
        return value == null ? 0d : value.doubleValue();
    }

    @Override
    public BigDecimal getBigDecimal(int parameterIndex) throws SQLException {
        return (BigDecimal) outValue(parameterIndex, Types.NUMERIC, "BigDecimal");
    }

    @Override
    @Deprecated
    public BigDecimal getBigDecimal(int parameterIndex, int scale) throws SQLException {
        // The callable form ignores the scale, as pgjdbc does.
        return (BigDecimal) outValue(parameterIndex, Types.NUMERIC, "BigDecimal");
    }

    @Override
    public byte[] getBytes(int parameterIndex) throws SQLException {
        return (byte[]) outValue(parameterIndex, Types.BINARY, "Bytes");
    }
}