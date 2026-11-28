package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.PGNotification;
import org.stuntgres.copy.CopyManager;
import org.stuntgres.copy.CopyOperation;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.pq.PqException;

/**
 * Rejects the connection methods whose owning parts are not merged yet and answers the
 * transaction status; the entry point of the FEATURES chain above the CORE chain.
 */
abstract class ConnFeatureRoot extends ConnMetaData implements BaseConnection {
    ConnFeatureRoot(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public PGNotification[] getNotifications() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getNotifications()");
    }

    @Override
    public PGNotification[] getNotifications(int timeoutMillis) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getNotifications(int)");
    }

    @Override
    public CopyManager getCopyAPI() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getCopyAPI()");
    }

    @Override
    public LargeObjectManager getLargeObjectAPI() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "getLargeObjectAPI()");
    }

    @Override
    public void resetDatabase() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "resetDatabase()");
    }

    @Override
    public byte[] dump() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "dump()");
    }

    @Override
    public void restore(byte[] dump) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "restore(byte[])");
    }

    /** Starts a COPY operation; its owner (COPY-01A-IN) is not merged yet. */
    @Override
    public CopyOperation startCopy(String sql) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "startCopy(String)");
    }

    /** Returns a {@link org.stuntgres.pq.TransactionStatus} constant for the connection. */
    @Override
    public int transactionStatus() throws SQLException {
        lock.lock();
        try {
            return pq().transactionStatus();
        } catch (PqException e) {
            throw failure(e);
        } finally {
            lock.unlock();
        }
    }
}
