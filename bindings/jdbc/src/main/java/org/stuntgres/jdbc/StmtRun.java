package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.List;
import org.stuntgres.PGProperty;
import org.stuntgres.core.JdbcEscapes;
import org.stuntgres.core.NativeSql;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.core.ParamValue;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Executes statements and hands out row results under the connection lock. */
abstract class StmtRun extends StmtCore {
    private static final String[] NO_RETURNING_COLUMNS = new String[0];
    private static final int[] NO_PARAMETER_INTS = new int[0];
    private static final byte[][] NO_PARAMETER_VALUES = new byte[0][];
    private static final String COPY_MESSAGE =
            "COPY commands are only supported using the CopyManager API.";

    StmtRun(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    // The caller holds connection.lock for all internal execution and result methods.
    final List<NativeStatement> parse(String sql, boolean withParameters,
            String[] returningColumns) throws SQLException {
        if (sql == null) {
            throw Errors.invalidValue("sql", null);
        }
        if (sql.indexOf('\0') >= 0) {
            throw new PSQLException("The statement text contains a NUL character.",
                    PSQLState.PROTOCOL_VIOLATION);
        }
        boolean scs = connection.standardConformingStrings();
        String text = escapeProcessing ? JdbcEscapes.replace(sql, scs) : sql;
        List<NativeStatement> statements = NativeSql.parse(text, scs, withParameters,
                returningColumns, PGProperty.QUOTE_RETURNING_IDENTIFIERS.getBoolean(connection.info));
        keysRequested = returningColumns.length != 0;
        return statements;
    }

    final void runText(String sql, String[] returningColumns) throws SQLException {
        checkOpen();
        List<NativeStatement> statements = parse(sql, false, returningColumns);
        if (keysRequested && statements.size() > 1) {
            // Keep the RETURNING rewrite, but expose composite rowsets as ordinary results.
            keysRequested = false;
        }
        runParsed(statements, null);
    }

    final void runParsed(List<NativeStatement> statements, ParamValue[] parameters)
            throws SQLException {
        checkOpen();
        if (closeOnCompletion && !openResultSets.isEmpty()) {
            // Discard old unhanded rows so teardown can complete on the last live result.
            SQLException failure = closeUnhandedResults(null);
            if (failure != null) {
                throw failure;
            }
        }
        closeResults();
        if (statements.isEmpty()) {
            if (closed) {
                throw Errors.closedStatement();
            }
            return;
        }

        boolean single = statements.size() == 1;
        int token = connection.beginExecute(statements.get(0), statements.size() > 1);
        Throwable primary = null;
        try {
            try {
                executing = true;
                startTimer();
                int offset = 0;
                for (NativeStatement statement : statements) {
                    results.add(execOne(statement, parameters, offset, single));
                    offset += statement.parameterCount();
                }
            } catch (Throwable failure) {
                primary = failure;
                throw failure;
            } finally {
                finishExecution(token, primary);
            }
            // Completion blocks handout, not SQL or its execution cleanup.
            if (closed) {
                throw Errors.closedStatement();
            }
        } catch (Throwable failure) {
            // The outcomes have not been handed out. Drop them without clearing new warnings.
            closeUnhandedResults(failure);
            keyParts.clear();
            resultIndex = 0;
            lastOid = 0;
            throw failure;
        }
    }

    private void finishExecution(int token, Throwable primary) throws SQLException {
        try {
            stopTimer();
        } catch (Throwable failure) {
            if (primary == null) {
                primary = failure;
                throw failure;
            }
            suppress(primary, failure);
        } finally {
            executing = false;
            try {
                connection.endExecute(token, primary != null);
            } catch (Throwable failure) {
                if (primary == null) {
                    throw failure;
                }
                if (primary instanceof SQLException first
                        && failure instanceof SQLException last && first != last) {
                    try {
                        first.setNextException(last);
                    } catch (Throwable recordingFailure) {
                        suppress(first, last);
                        suppress(first, recordingFailure);
                    }
                } else {
                    suppress(primary, failure);
                }
            }
        }
    }

    final StmtResult execOne(NativeStatement statement, ParamValue[] parameters, int offset,
            boolean single) throws SQLException {
        int count = statement.parameterCount();
        int[] oids = count == 0 ? NO_PARAMETER_INTS : new int[count];
        byte[][] values = count == 0 ? NO_PARAMETER_VALUES : new byte[count][];
        int[] formats = count == 0 ? NO_PARAMETER_INTS : new int[count];
        for (int i = 0; i < count; i++) {
            ParamValue value = parameters[offset + i];
            oids[i] = value.oid();
            values[i] = value.bytes();
            formats[i] = value.format();
        }
        return executeStatement(statement, oids, values, formats, single);
    }

    // The hook of the feature layer: the default reads the whole result at once.
    StmtResult executeStatement(NativeStatement statement, int[] oids, byte[][] values,
            int[] formats, boolean single) throws SQLException {
        PqConnection pq = connection.pq();
        try {
            PqResult result = pq.execParams(statement.sql(), oids, values, formats);
            int status = result.status();
            if (status == ExecStatus.COMMAND_OK) {
                connection.clearTransactionFailureIfRecovered();
            }
            try {
                drainNotices();
            } catch (Throwable failure) {
                if (isErrorStatus(status)) {
                    SQLException primary = serverError(result);
                    suppress(primary, failure);
                    throw primary;
                }
                throw failure;
            }
            return switch (status) {
                case ExecStatus.TUPLES_OK -> {
                    if (keysRequested && statement.returning()) {
                        keyParts.add(result);
                        yield commandResult(result);
                    }
                    yield new StmtResult(new PqResultData(result));
                }
                case ExecStatus.COMMAND_OK -> commandResult(result);
                case ExecStatus.EMPTY_QUERY -> new StmtResult(0);
                case ExecStatus.COPY_OUT -> throw refuseCopy(pq, true);
                case ExecStatus.COPY_IN, ExecStatus.COPY_BOTH -> throw refuseCopy(pq, false);
                case ExecStatus.FATAL_ERROR, ExecStatus.NONFATAL_ERROR, ExecStatus.BAD_RESPONSE ->
                    throw serverError(result);
                default -> throw new AssertionError("Unexpected result: " + ExecStatus.name(status));
            };
        } catch (PqException failure) {
            throw pqFailure(failure);
        }
    }

    final StmtResult commandResult(PqResult result) {
        lastOid = result.oidValue();
        String tuples = result.commandTuples();
        return new StmtResult(tuples.isEmpty() ? 0 : Long.parseLong(tuples));
    }

    final SQLException refuseCopy(PqConnection pq, boolean out) throws PqException, SQLException {
        PqResult error = null;
        boolean drained = false;
        try {
            if (out) {
                while (pq.getCopyData() != null) {
                    // Discard the COPY stream before collecting its completion.
                }
            } else {
                pq.putCopyEnd(COPY_MESSAGE);
            }
            for (PqResult result; (result = pq.getResult()) != null;) {
                if (!out && error == null && isErrorStatus(result.status())) {
                    error = result;
                }
            }
            drained = true;
            drainNotices();
        } catch (Throwable failure) {
            if (error == null) {
                throw failure;
            }
            SQLException primary = drained ? serverError(error)
                    : Errors.server(error, connection.logServerErrorDetail());
            suppress(primary, failure instanceof PqException e ? pqFailure(e) : failure);
            return primary;
        }
        if (out) {
            return new PSQLException(COPY_MESSAGE, PSQLState.NOT_IMPLEMENTED);
        }
        if (error == null) {
            throw new AssertionError("COPY ended without the server reporting its rejection");
        }
        return serverError(error);
    }

    final void drainNotices() throws SQLException {
        connection.drainNotices(this::addWarning);
    }

    final SQLException pqFailure(PqException failure) {
        // Collect admitted notices before mapping can retire a bad connection.
        Throwable noticeFailure = null;
        try {
            drainNotices();
        } catch (Throwable secondary) {
            noticeFailure = secondary;
        }
        SQLException primary = connection.failure(failure);
        if (noticeFailure != null) {
            suppress(primary, noticeFailure);
        }
        return primary;
    }

    final SQLException serverError(PqResult result) {
        return connection.serverError(result);
    }

    static final boolean isErrorStatus(int status) {
        return status == ExecStatus.FATAL_ERROR || status == ExecStatus.NONFATAL_ERROR
                || status == ExecStatus.BAD_RESPONSE;
    }

    static final void suppress(Throwable primary, Throwable secondary) {
        if (primary != secondary) {
            try {
                primary.addSuppressed(secondary);
            } catch (Throwable ignored) {
                // Recording a secondary failure must not replace the primary.
            }
        }
    }

    // The caller holds connection.lock. Closes a portal and its prepared statement,
    // best effort, and returns the first failure with later ones suppressed. When the
    // connection is open but the transaction is idle the server has already dropped the
    // portal, so only the named statement is closed; a closed connection sends nothing.
    final SQLException closePortal(String portal, String statement) {
        PqConnection pq;
        try {
            pq = connection.pq();
        } catch (SQLException closedConnection) {
            return null;
        }
        SQLException failure = null;
        boolean portalExists;
        try {
            portalExists = pq.transactionStatus() != TransactionStatus.IDLE;
        } catch (PqException e) {
            failure = pqFailure(e);
            portalExists = false;
        }
        if (portalExists) {
            try {
                PqResult result = pq.closePortal(portal);
                if (isErrorStatus(result.status())) {
                    failure = recordFailure(failure,
                            Errors.server(result, connection.logServerErrorDetail()));
                }
            } catch (PqException e) {
                failure = recordFailure(failure, pqFailure(e));
            }
        }
        try {
            PqResult result = pq.closePrepared(statement);
            if (isErrorStatus(result.status())) {
                failure = recordFailure(failure,
                        Errors.server(result, connection.logServerErrorDetail()));
            }
        } catch (PqException e) {
            failure = recordFailure(failure, pqFailure(e));
        }
        return failure;
    }

    private static SQLException recordFailure(SQLException primary, SQLException secondary) {
        if (primary == null) {
            return secondary;
        }
        suppress(primary, secondary);
        return primary;
    }

    final PgResultSet resultSet(int index) throws SQLException {
        if (index < 0 || index >= results.size()) {
            return null;
        }
        StmtResult result = results.get(index);
        if (result.rows == null) {
            return null;
        }
        if (result.resultSet == null) {
            PgResultSet rows = new PgResultSet(this, connection, result.rows, resultSetType,
                    resultSetConcurrency, resultSetHoldability, maxRows, maxFieldSize);
            openResultSets.add(rows);
            result.resultSet = rows;
        }
        return result.resultSet;
    }

    @Override
    public boolean execute(String sql) throws SQLException {
        connection.lock.lock();
        try {
            runText(sql, NO_RETURNING_COLUMNS);
            return !results.isEmpty() && results.get(0).rows != null;
        } finally {
            connection.lock.unlock();
        }
    }
}
