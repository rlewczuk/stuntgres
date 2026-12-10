package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.stuntgres.PGStatement;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqLibrary;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;

/** Stuntgres implementation of a JDBC statement. */
public class PgStatement extends StmtExtensions implements Statement, PGStatement {
    PgStatement(PgConnection connection, int type, int concurrency, int holdability) {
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
            if (isErrorStatus(prepared.status())) {
                SQLException failure = serverError(prepared);
                record(failure, closePortal(portalName, statementName));
                throw failure;
            }
            PqResult bound = pq.bindPortal(portalName, statementName, oids, values, formats);
            if (isErrorStatus(bound.status())) {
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
        return dispatchResult(pq, statement, first, portalName, statementName);
    }

    // The caller holds connection.lock. The row limit is never zero here: the gate
    // requires a fetch size above zero.
    private int firstLimit() {
        return maxRows > 0 ? Math.min(fetchSize, maxRows) : fetchSize;
    }

    @Override
    public void setLargeMaxRows(long arg0) throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "setLargeMaxRows(long)");
    }

    @Override
    public long getLargeMaxRows() throws SQLException {
        throw Errors.notImplemented(PgStatement.class, "getLargeMaxRows()");
    }
}
