package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.PGStatement;

/** Statement-local extension settings and access to the retained command OID. */
abstract class StmtExtensions extends StmtKeys implements PGStatement {
    // Guarded by connection.lock.
    private int prepareThreshold;
    private boolean adaptiveFetch;
    private boolean useServerPrepare;

    StmtExtensions(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
        prepareThreshold = connection.defaultPrepareThreshold;
        adaptiveFetch = connection.defaultAdaptiveFetch;
    }

    /** {@inheritDoc} */
    @Override
    public long getLastOID() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (resultIndex >= results.size()) {
                return 0;
            }
            return results.get(resultIndex).rows != null ? -1 : lastOid;
        } finally {
            connection.lock.unlock();
        }
    }

    /** {@inheritDoc} */
    @Override
    @Deprecated
    public void setUseServerPrepare(boolean flag) throws SQLException {
        connection.lock.lock();
        try {
            useServerPrepare = flag;
        } finally {
            connection.lock.unlock();
        }
    }

    /** {@inheritDoc} */
    @Override
    @Deprecated
    public boolean isUseServerPrepare() {
        connection.lock.lock();
        try {
            return useServerPrepare;
        } finally {
            connection.lock.unlock();
        }
    }

    /** {@inheritDoc} */
    @Override
    public void setPrepareThreshold(int threshold) throws SQLException {
        connection.lock.lock();
        try {
            prepareThreshold = threshold;
        } finally {
            connection.lock.unlock();
        }
    }

    /** {@inheritDoc} */
    @Override
    public int getPrepareThreshold() {
        connection.lock.lock();
        try {
            return prepareThreshold;
        } finally {
            connection.lock.unlock();
        }
    }

    /** {@inheritDoc} */
    @Override
    public void setAdaptiveFetch(boolean adaptiveFetch) {
        connection.lock.lock();
        try {
            this.adaptiveFetch = adaptiveFetch;
        } finally {
            connection.lock.unlock();
        }
    }

    /** {@inheritDoc} */
    @Override
    public boolean getAdaptiveFetch() {
        connection.lock.lock();
        try {
            return adaptiveFetch;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        if (iface.isInstance(this)) {
            return iface.cast(this);
        }
        throw Errors.cannotUnwrap(iface);
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) {
        return iface.isInstance(this);
    }
}
