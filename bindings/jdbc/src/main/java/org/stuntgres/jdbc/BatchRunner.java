package org.stuntgres.jdbc;

import java.sql.BatchUpdateException;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Arrays;
import java.util.List;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.core.ParamValue;

/**
 * Runs one batch entry by entry under the connection lock and builds its outcomes. The
 * results of the entries are dropped; only their update counts are returned.
 */
final class BatchRunner {
    private BatchRunner() {
    }

    /**
     * Executes the entries and returns one update count per entry.
     *
     * @param statement the batch-owning statement; the caller holds connection.lock
     * @param entries the parsed statements of each entry, in add order
     * @param parameters one parameter array per entry, or null for a statement batch
     * @return one count per entry; an entry whose last result is rows counts zero
     * @throws BatchUpdateException when an entry fails; the batch stops at that entry
     * @throws SQLException when the run or its cleanup fails
     */
    static long[] run(StmtRun statement, List<List<NativeStatement>> entries,
            List<ParamValue[]> parameters) throws SQLException {
        statement.closeResults();
        long[] counts = new long[entries.size()];
        NativeStatement first = firstStatement(entries);
        if (first == null) {
            return counts;
        }
        int token = statement.connection.beginExecute(first, true);
        Throwable primary = null;
        int failedEntry = -1;
        String failedSql = null;
        try {
            try {
                statement.executing = true;
                statement.startTimer();
                for (int index = 0; index < entries.size(); index++) {
                    List<NativeStatement> entry = entries.get(index);
                    long count = 0;
                    try {
                        ParamValue[] values = parameters == null ? null : parameters.get(index);
                        for (NativeStatement nativeStatement : entry) {
                            failedSql = nativeStatement.sql();
                            StmtResult outcome =
                                    statement.execOne(nativeStatement, values, 0, false);
                            count = outcome.rows == null ? outcome.count : 0;
                        }
                    } catch (SQLException failure) {
                        failedEntry = index;
                        throw failure;
                    }
                    counts[index] = count;
                }
            } catch (Throwable failure) {
                primary = failure;
                throw failure;
            } finally {
                cleanup(statement, token, primary);
            }
        } catch (SQLException failure) {
            if (failedEntry < 0) {
                throw failure;
            }
            throw batchFailure(failedEntry, failedSql, failure, counts);
        }
        return counts;
    }

    private static NativeStatement firstStatement(List<List<NativeStatement>> entries) {
        for (List<NativeStatement> entry : entries) {
            if (!entry.isEmpty()) {
                return entry.get(0);
            }
        }
        return null;
    }

    /**
     * Stops the timer, clears the running state and ends the execution, recording each
     * cleanup failure instead of losing the primary one.
     */
    private static void cleanup(StmtRun statement, int token, Throwable primary)
            throws SQLException {
        try {
            statement.stopTimer();
        } catch (Throwable failure) {
            if (primary == null) {
                primary = failure;
                throw failure;
            }
            record(primary, failure);
        } finally {
            statement.executing = false;
            try {
                statement.connection.endExecute(token, primary != null);
            } catch (Throwable failure) {
                if (primary == null) {
                    throw failure;
                }
                record(primary, failure);
            }
        }
    }

    private static BatchUpdateException batchFailure(int index, String sql, SQLException cause,
            long[] counts) {
        Arrays.fill(counts, Statement.EXECUTE_FAILED);
        BatchUpdateException failure = new BatchUpdateException(
                "Batch entry " + index + " " + sql + " failed: " + cause.getMessage(),
                cause.getSQLState(), 0, counts, cause);
        failure.setNextException(cause);
        return failure;
    }

    private static void record(Throwable primary, Throwable secondary) {
        if (primary == secondary) {
            return;
        }
        if (primary instanceof SQLException first && secondary instanceof SQLException last) {
            try {
                first.setNextException(last);
                return;
            } catch (Throwable recordingFailure) {
                suppress(first, last);
                suppress(first, recordingFailure);
                return;
            }
        }
        suppress(primary, secondary);
    }

    private static void suppress(Throwable primary, Throwable secondary) {
        try {
            primary.addSuppressed(secondary);
        } catch (Throwable ignored) {
            // Recording a secondary failure must not replace the primary.
        }
    }
}