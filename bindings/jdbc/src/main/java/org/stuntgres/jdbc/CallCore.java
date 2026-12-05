package org.stuntgres.jdbc;

import java.sql.CallableStatement;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.sql.Types;
import org.stuntgres.core.CallEscape;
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