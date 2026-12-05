package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqLibrary;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;

/**
 * Fetch in slices: a single statement whose rows can be read incrementally is bound to
 * a server-side portal and executed with the fetch size as its row limit. Every other
 * execution reads its result completely through {@link StmtRun}.
 */
abstract class StmtFeatures extends StmtExtensions {
    StmtFeatures(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    StmtResult executeStatement(NativeStatement statement, int[] oids, byte[][] values,
            int[] formats, boolean single) throws SQLException {
        if (!usePortal(single)) {
            return super.executeStatement(statement, oids, values, formats, single);
        }
        return executePortal(statement, oids, values, formats);
    }

    // The caller holds connection.lock. Feature tests stay first: they need no lock.
    // The close features are required too: every portal and its named statement are
    // released through them, and an absent function must mean a complete read here
    // rather than a failure from ResultSet.close().
    private boolean usePortal(boolean single) throws SQLException {
        if (!PqLibrary.hasFeature(Feature.CLOSE_PREPARED)
                || !PqLibrary.hasFeature(Feature.CLOSE_PORTAL)
                || !PqLibrary.hasFeature(Feature.EXT_BIND_PORTAL)
                || !PqLibrary.hasFeature(Feature.EXT_EXECUTE_PORTAL)
                || !PqLibrary.hasFeature(Feature.EXT_RESULT_SUSPENDED)) {
            return false;
        }
        return single && !keysRequested
                && resultSetType == ResultSet.TYPE_FORWARD_ONLY
                && resultSetConcurrency == ResultSet.CONCUR_READ_ONLY
                && resultSetHoldability == ResultSet.CLOSE_CURSORS_AT_COMMIT
                && fetchSize > 0
                && !connection.getAutoCommit()
                && connection.transactionStatus() != TransactionStatus.IDLE;
    }

    // The caller holds connection.lock.
    private StmtResult executePortal(NativeStatement statement, int[] oids, byte[][] values,
            int[] formats) throws SQLException {
        PqConnection pq = connection.pq();
        long sequence = connection.portalSequence++;
        String statementName = "stuntgres_s" + sequence;
        String portalName = "stuntgres_p" + sequence;
        PqResult first;
        try {
            PqResult prepared = pq.prepare(statementName, statement.sql(), oids);
            if (StmtRun.isErrorStatus(prepared.status())) {
                SQLException failure = serverError(prepared);
                record(failure, closePortal(portalName, statementName));
                throw failure;
            }
            PqResult bound = pq.bindPortal(portalName, statementName, oids, values, formats);
            if (StmtRun.isErrorStatus(bound.status())) {
                SQLException failure = serverError(bound);
                record(failure, closePortal(portalName, statementName));
                throw failure;
            }
            first = pq.executePortal(portalName, firstLimit());
        } catch (PqException failure) {
            SQLException mapped = connection.failureWithNotices(failure, this);
            record(mapped, closePortal(portalName, statementName));
            throw mapped;
        }
        int status = first.status();
        if (status == ExecStatus.COMMAND_OK) {
            connection.clearTransactionFailureIfRecovered();
        }
        try {
            drainNotices();
        } catch (Throwable failure) {
            if (StmtRun.isErrorStatus(status)) {
                SQLException primary = serverError(first);
                StmtRun.suppress(primary, failure);
                record(primary, closePortal(portalName, statementName));
                throw primary;
            }
            record(failure, closePortal(portalName, statementName));
            throw failure;
        }
        switch (status) {
            case ExecStatus.TUPLES_OK -> {
                PortalRows rows = new PortalRows(this, statementName, portalName, first);
                rows.closeIfComplete();
                return new StmtResult(rows);
            }
            case ExecStatus.COMMAND_OK -> {
                fail(closePortal(portalName, statementName));
                return commandResult(first);
            }
            case ExecStatus.EMPTY_QUERY -> {
                fail(closePortal(portalName, statementName));
                return new StmtResult(0);
            }
            case ExecStatus.COPY_OUT -> {
                fail(closePortal(portalName, statementName));
                throw copyFailure(pq, true);
            }
            case ExecStatus.COPY_IN, ExecStatus.COPY_BOTH -> {
                fail(closePortal(portalName, statementName));
                throw copyFailure(pq, false);
            }
            case ExecStatus.FATAL_ERROR, ExecStatus.NONFATAL_ERROR, ExecStatus.BAD_RESPONSE -> {
                SQLException failure = serverError(first);
                record(failure, closePortal(portalName, statementName));
                throw failure;
            }
            // No Java binding calls SPQsetChunkedRowsMode, so a chunked result is unreachable
            // today; a future enabling must not leak the open portal and its named statement
            // before the assertion fires.
            case ExecStatus.TUPLES_CHUNK -> {
                AssertionError failure =
                        new AssertionError("Unexpected result: " + ExecStatus.name(status));
                record(failure, closePortal(portalName, statementName));
                throw failure;
            }
            default -> throw new AssertionError("Unexpected result: " + ExecStatus.name(status));
        }
    }

    // The caller holds connection.lock. The row limit is never zero here: the gate
    // requires a fetch size above zero.
    private int firstLimit() {
        return maxRows > 0 ? Math.min(fetchSize, maxRows) : fetchSize;
    }

    private static void fail(SQLException failure) throws SQLException {
        if (failure != null) {
            throw failure;
        }
    }

    // The caller holds connection.lock.
    private SQLException copyFailure(PqConnection pq, boolean out) throws SQLException {
        try {
            return refuseCopy(pq, out);
        } catch (PqException failure) {
            return connection.failureWithNotices(failure, this);
        }
    }

    private static void record(Throwable primary, SQLException secondary) {
        if (secondary != null) {
            StmtRun.suppress(primary, secondary);
        }
    }
}