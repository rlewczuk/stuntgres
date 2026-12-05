package org.stuntgres.jdbc;

import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.List;
import org.stuntgres.core.ConversionContext;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.core.ParamValue;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Stores prepared SQL and its bindings, and executes through the statement result chain. */
abstract class PsCore extends PgStatement implements PreparedStatement {
    private static final int MAX_PARAMETERS = 65535;
    private static final ParamValue[] NO_PARAMETERS = new ParamValue[0];
    private static final String[] NO_COLUMNS = {};

    final String sql;
    final List<NativeStatement> statements;
    // Guarded by connection.lock. A null slot is unset; a ParamValue can carry SQL NULL.
    final ParamValue[] parameters;

    // The connection factory holds connection.lock.
    PsCore(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, type, concurrency, holdability);
        this.sql = sql;
        // A null column array requests no generated keys, like an empty one.
        statements = parse(sql, true,
                returningColumns == null ? NO_COLUMNS : returningColumns);
        int count = 0;
        for (NativeStatement statement : statements) {
            count += statement.parameterCount();
        }
        if (count > MAX_PARAMETERS) {
            throw new PSQLException(
                    "A statement can have at most 65535 parameters; this one has " + count + ".",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
        parameters = count == 0 ? NO_PARAMETERS : new ParamValue[count];
        poolable = true;
    }

    final void bind(int parameterIndex, ParamValue value) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (parameterIndex < 1 || parameterIndex > parameters.length) {
                throw Errors.parameterIndex(parameterIndex, parameters.length);
            }
            parameters[parameterIndex - 1] = value;
        } finally {
            connection.lock.unlock();
        }
    }

    final ConversionContext context() {
        return connection.conversionContext();
    }

    // The caller holds connection.lock.
    final void checkParameters() throws SQLException {
        for (int i = 0; i < parameters.length; i++) {
            if (parameters[i] == null) {
                throw new PSQLException("No value specified for parameter " + (i + 1) + ".",
                        PSQLState.INVALID_PARAMETER_VALUE);
            }
        }
    }

    @Override
    public void clearParameters() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            Arrays.fill(parameters, null);
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock.
    private void runPrepared() throws SQLException {
        checkOpen();
        checkParameters();
        runParsed(statements, parameters);
    }

    @Override
    public boolean execute() throws SQLException {
        connection.lock.lock();
        try {
            runPrepared();
            return !results.isEmpty() && results.get(0).rows != null;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public ResultSet executeQuery() throws SQLException {
        connection.lock.lock();
        try {
            runPrepared();
            if (results.isEmpty() || results.get(0).rows == null) {
                throw new PSQLException("No results were returned by the query.",
                        PSQLState.NO_DATA);
            }
            if (results.size() > 1) {
                throw new PSQLException("Multiple ResultSets were returned by the query.",
                        PSQLState.TOO_MANY_RESULTS);
            }
            return resultSet(0);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int executeUpdate() throws SQLException {
        long count = runUpdate();
        return count > Integer.MAX_VALUE ? SUCCESS_NO_INFO : (int) count;
    }

    @Override
    public long executeLargeUpdate() throws SQLException {
        return runUpdate();
    }

    private long runUpdate() throws SQLException {
        connection.lock.lock();
        try {
            runPrepared();
            int size = results.size();
            for (int i = 0; i < size; i++) {
                if (results.get(i).rows != null) {
                    throw new PSQLException("A result was returned when none was expected.",
                            PSQLState.TOO_MANY_RESULTS);
                }
            }
            return size == 0 ? 0 : results.get(0).count;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public String toString() {
        return sql;
    }

    private static PSQLException refusesSqlText() {
        return new PSQLException(
                "A PreparedStatement cannot execute a statement text given to the method.",
                PSQLState.WRONG_OBJECT_TYPE);
    }

    @Override
    public boolean execute(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public ResultSet executeQuery(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public boolean execute(String sql, int autoGeneratedKeys) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public boolean execute(String sql, int[] columnIndexes) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public boolean execute(String sql, String[] columnNames) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql, int autoGeneratedKeys) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql, int[] columnIndexes) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql, String[] columnNames) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql, int autoGeneratedKeys) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql, int[] columnIndexes) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql, String[] columnNames) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public void addBatch(String sql) throws SQLException {
        throw refusesSqlText();
    }
}
