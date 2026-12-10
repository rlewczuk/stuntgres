package org.stuntgres.jdbc;

import java.math.BigDecimal;
import java.sql.Array;
import java.sql.CallableStatement;
import java.sql.Date;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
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
import org.stuntgres.core.ParamValue;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Registers OUT parameters, executes a call and keeps the single OUT row for the
 * getters, following the registration and execution rules of design sections 3.2 to 3.5.
 */
abstract class CallCore extends PgPreparedStatement implements CallableStatement {
    private static final String[] NO_RETURNING_COLUMNS = new String[0];

    final boolean isFunction;
    private final int[] registered;
    private final int[] checked;
    private int registeredCount;
    private Object[] callResult;
    private int lastIndex;

    CallCore(PgConnection connection, CallEscape call, int type, int concurrency,
            int holdability) throws SQLException {
        super(connection, call.sql(), type, concurrency, holdability, NO_RETURNING_COLUMNS);
        this.isFunction = call.isFunction();
        this.registered = new int[parameters.length];
        this.checked = new int[parameters.length];
        this.registeredCount = 0;
        this.lastIndex = 0;
    }

    @Override
    public void registerOutParameter(int parameterIndex, int sqlType) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            int stored = normalize(sqlType);
            if (!isFunction) {
                throw new PSQLException(
                        "This statement does not declare a function OUT parameter.",
                        PSQLState.STATEMENT_NOT_ALLOWED_IN_FUNCTION_CALL);
            }
            if (parameterIndex < 1 || parameterIndex > parameters.length) {
                throw Errors.parameterIndex(parameterIndex, parameters.length);
            }
            int slot = parameterIndex - 1;
            if (registered[slot] == 0) {
                registeredCount++;
            }
            registered[slot] = stored;
            checked[slot] = checkType(stored);
            if (parameters[slot] == null) {
                // The server drops a void argument from a function call.
                bind(parameterIndex, new ParamValue(Oid.VOID, null));
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void registerOutParameter(int parameterIndex, int sqlType, int scale)
            throws SQLException {
        // The scale does not change the type of the value the call returns.
        registerOutParameter(parameterIndex, sqlType);
    }

    @Override
    public boolean execute() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (!hasRegisteredOut()) {
                return super.execute();
            }
            executeRegistered();
            return false;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int executeUpdate() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (isFunction) {
                execute();
                return 0;
            }
            return super.executeUpdate();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public long executeLargeUpdate() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (hasRegisteredOut()) {
                execute();
                throw noRow();
            }
            return super.executeLargeUpdate();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public ResultSet executeQuery() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (!hasRegisteredOut()) {
                return super.executeQuery();
            }
            execute();
            throw new PSQLException("No results were returned by the query.",
                    PSQLState.NO_DATA);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean wasNull() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (lastIndex == 0 || callResult == null) {
                throw new PSQLException(
                        "wasNull cannot be called before a getter read a value.",
                        PSQLState.OBJECT_NOT_IN_STATE);
            }
            return callResult[lastIndex - 1] == null;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Object getObject(int parameterIndex) throws SQLException {
        return outValue(parameterIndex);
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

    final Object outValue(int parameterIndex) throws SQLException {
        connection.lock.lock();
        try {
            return readOut(parameterIndex);
        } finally {
            connection.lock.unlock();
        }
    }

    final Object outValue(int parameterIndex, int sqlType, String getterName)
            throws SQLException {
        connection.lock.lock();
        try {
            Object value = readOut(parameterIndex);
            if (checked[parameterIndex - 1] != sqlType) {
                throw new PSQLException("Parameter of type java.sql.Types="
                        + checked[parameterIndex - 1] + " was registered, but call to get"
                        + getterName + " was made.",
                        PSQLState.MOST_SPECIFIC_TYPE_DOES_NOT_MATCH);
            }
            return value;
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock.
    private Object readOut(int parameterIndex) throws SQLException {
        checkOpen();
        if (registeredCount == 0) {
            throw new PSQLException("No function output parameters were registered.",
                    PSQLState.OBJECT_NOT_IN_STATE);
        }
        if (callResult == null) {
            throw new PSQLException("The call has not been executed.", PSQLState.NO_DATA);
        }
        if (parameterIndex < 1 || parameterIndex > parameters.length) {
            throw Errors.parameterIndex(parameterIndex, parameters.length);
        }
        lastIndex = parameterIndex;
        return callResult[parameterIndex - 1];
    }

    // The caller holds connection.lock.
    private boolean hasRegisteredOut() {
        return isFunction && registeredCount > 0;
    }

    // The caller holds connection.lock. Consumes the call's single OUT row.
    private void executeRegistered() throws SQLException {
        if (!super.execute()) {
            throw noRow();
        }
        PgResultSet rows = resultSet(0);
        try {
            if (rows == null || !rows.next()) {
                throw noRow();
            }
            ResultSetMetaData meta = rows.getMetaData();
            int columns = meta.getColumnCount();
            if (columns != registeredCount) {
                throw new PSQLException("The call returned " + columns
                        + " columns for " + registeredCount + " registered OUT parameters.",
                        PSQLState.SYNTAX_ERROR);
            }
            lastIndex = 0;
            Object[] values = new Object[parameters.length];
            int slot = 0;
            for (int column = 1; column <= columns; column++) {
                while (registered[slot] == 0) {
                    slot++;
                }
                Object value = rows.getObject(column);
                int columnType = meta.getColumnType(column);
                int expected = registered[slot];
                if (columnType != expected) {
                    if (columnType == Types.DOUBLE && expected == Types.REAL) {
                        if (value != null) {
                            value = ((Double) value).floatValue();
                        }
                    } else if (columnType != Types.REF_CURSOR || expected != Types.OTHER) {
                        throw new PSQLException("The call returned a column of JDBC type "
                                + columnType + " where type " + expected
                                + " was registered.",
                                PSQLState.DATA_TYPE_MISMATCH);
                    }
                }
                values[slot] = value;
                slot++;
            }
            callResult = values;
        } finally {
            try {
                if (rows != null) {
                    rows.close();
                }
            } finally {
                results.clear();
                resultIndex = 0;
            }
        }
    }

    private static PSQLException noRow() {
        return new PSQLException("The call returned no result row to read.", PSQLState.NO_DATA);
    }

    // Maps a registered JDBC type to the type the result column must report.
    private static int normalize(int sqlType) {
        return switch (sqlType) {
            case Types.TINYINT -> Types.SMALLINT;
            case Types.LONGVARCHAR -> Types.VARCHAR;
            case Types.DECIMAL -> Types.NUMERIC;
            case Types.FLOAT -> Types.DOUBLE;
            case Types.VARBINARY, Types.LONGVARBINARY -> Types.BINARY;
            case Types.BOOLEAN -> Types.BIT;
            default -> sqlType;
        };
    }

    // Maps a stored type to the type a typed getter must match.
    private static int checkType(int storedType) {
        if (storedType == Types.CHAR || storedType == Types.LONGVARCHAR) {
            return Types.VARCHAR;
        }
        if (storedType == Types.FLOAT) {
            return Types.REAL;
        }
        return storedType;
    }
}