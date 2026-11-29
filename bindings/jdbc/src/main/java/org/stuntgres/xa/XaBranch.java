package org.stuntgres.xa;

import java.sql.Connection;
import java.sql.SQLException;
import javax.sql.XAConnection;
import javax.transaction.xa.XAException;
import javax.transaction.xa.XAResource;
import javax.transaction.xa.Xid;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.ds.PGPooledConnection;

/**
 * The XA branch state machine of an XA connection (JDBC-FEATURES 10.3): {@code start},
 * {@code end}, {@code forget}, {@code isSameRM}, the transaction timeouts and the
 * restricted handle. Part XA-02A keeps the branch bookkeeping here; part XA-02B adds
 * {@code prepare}, {@code commit}, {@code rollback} and {@code recover} on top of it.
 */
abstract class XaBranch extends PGPooledConnection implements XAConnection, XAResource {
    /** No branch is associated with the connection. */
    static final int IDLE = 0;

    /** A branch has been started and not yet ended. */
    static final int ACTIVE = 1;

    /** The current branch has ended and waits for the part XA-02B decisions. */
    static final int ENDED = 2;

    /** The physical connection this branch drives. */
    final BaseConnection connection;

    /** The branch state: {@link #IDLE}, {@link #ACTIVE} or {@link #ENDED}. */
    int state = IDLE;

    /** The branch started here; it is retained through {@link #ENDED}. */
    Xid currentXid;

    /** The branch prepared by part XA-02B, cleared by a new start. */
    Xid preparedXid;

    /** The branch committed by part XA-02B, cleared by a new start. */
    Xid committedXid;

    /** The autocommit value read before the branch was started. */
    boolean localAutoCommit;

    /**
     * Creates a branch coordinator over the given physical connection.
     *
     * @param connection the physical connection this branch drives
     * @throws SQLException when the pooled connection cannot be created
     */
    XaBranch(BaseConnection connection) throws SQLException {
        super(connection, true, true);
        this.connection = connection;
    }

    /**
     * Returns a handle over the physical connection and, outside a branch, switches the
     * physical connection to autocommit on. A handle obtained while a branch is active
     * refuses its transaction methods.
     *
     * @return the pooled handle over the physical connection
     * @throws SQLException when the handle cannot be created or autocommit cannot be set
     */
    @Override
    public Connection getConnection() throws SQLException {
        Connection handle = super.getConnection();
        if (state == IDLE) {
            connection.setAutoCommit(true);
        }
        return handle;
    }

    /**
     * Returns this branch as the resource the transaction manager drives.
     *
     * @return this object
     */
    @Override
    public XAResource getXAResource() {
        return this;
    }

    /**
     * Reports whether a branch is associated with the connection, which makes the pooled
     * handle refuse its transaction methods.
     *
     * @return whether the state is not {@link #IDLE}
     */
    @Override
    protected boolean isXaBranchActive() {
        return state != IDLE;
    }

    /**
     * Starts a new branch or joins the ended one (JDBC-FEATURES 10.3). A new branch reads
     * the physical autocommit value and switches autocommit off; a refused call changes
     * nothing.
     *
     * @param xid the branch identifier
     * @param flags {@code TMNOFLAGS}, {@code TMRESUME} or {@code TMJOIN}
     * @throws XAException on a refused call, with the code of the state table
     */
    @Override
    public void start(Xid xid, int flags) throws XAException {
        if (xid == null || (flags != TMNOFLAGS && flags != TMRESUME && flags != TMJOIN)) {
            throw fail("start: invalid xid or flags.", null, XAException.XAER_INVAL);
        }
        if (state == ACTIVE) {
            throw fail("start: a branch is already active on this connection.", null,
                    XAException.XAER_PROTO);
        }
        if (flags == TMRESUME) {
            throw fail("start: suspend and resume are not supported.", null,
                    XAException.XAER_RMERR);
        }
        if (flags == TMJOIN && (state != ENDED || !xid.equals(currentXid))) {
            throw fail("start: no ended branch with that xid to join.", null,
                    XAException.XAER_RMERR);
        }
        if (flags == TMNOFLAGS && state == ENDED) {
            throw fail("start: cannot begin a new branch while one is ended.", null,
                    XAException.XAER_RMERR);
        }
        if (flags == TMNOFLAGS) {
            boolean previous;
            try {
                previous = connection.getAutoCommit();
                connection.setAutoCommit(false);
            } catch (SQLException e) {
                throw fail("start: cannot turn autocommit off for the branch.", e,
                        XAException.XAER_RMERR);
            }
            localAutoCommit = previous;
        }
        state = ACTIVE;
        currentXid = xid;
        preparedXid = null;
        committedXid = null;
    }

    /**
     * Ends the active branch (JDBC-FEATURES 10.3). A success or failure end keeps the
     * branch identifier and leaves autocommit off for part XA-02B; a refused call changes
     * nothing.
     *
     * @param xid the branch identifier of the active branch
     * @param flags {@code TMSUCCESS}, {@code TMFAIL} or {@code TMSUSPEND}
     * @throws XAException on a refused call, with the code of the state table
     */
    @Override
    public void end(Xid xid, int flags) throws XAException {
        if (xid == null
                || (flags != TMSUCCESS && flags != TMFAIL && flags != TMSUSPEND)) {
            throw fail("end: invalid xid or flags.", null, XAException.XAER_INVAL);
        }
        if (state != ACTIVE || !xid.equals(currentXid)) {
            throw fail("end: no active branch with that xid.", null, XAException.XAER_PROTO);
        }
        if (flags == TMSUSPEND) {
            throw fail("end: suspend is not supported.", null, XAException.XAER_RMERR);
        }
        state = ENDED;
    }

    /**
     * Refuses to forget a heuristic completion, because this resource never has one
     * (JDBC-FEATURES 10.3). The refusal changes no state.
     *
     * @param xid the branch identifier, which is not inspected
     * @throws XAException on every call, with {@code XAER_NOTA}
     */
    @Override
    public void forget(Xid xid) throws XAException {
        throw fail("forget: there is no heuristic completion to forget.", null,
                XAException.XAER_NOTA);
    }

    /**
     * Reports whether the given resource is this branch; two connections are never the
     * same resource manager (JDBC-FEATURES 10.3).
     *
     * @param other the resource to compare, which may be {@code null}
     * @return whether {@code other} is this object
     * @throws XAException declared by {@link XAResource}; this method never throws it
     */
    @Override
    public boolean isSameRM(XAResource other) throws XAException {
        return other == this;
    }

    /**
     * Returns the transaction timeout, which is not implemented (JDBC-FEATURES 10.3).
     *
     * @return always {@code 0}
     * @throws XAException declared by {@link XAResource}; this method never throws it
     */
    @Override
    public int getTransactionTimeout() throws XAException {
        return 0;
    }

    /**
     * Attempts to set the transaction timeout, which is not implemented
     * (JDBC-FEATURES 10.3).
     *
     * @param seconds the timeout in seconds, which is ignored
     * @return always {@code false}
     * @throws XAException declared by {@link XAResource}; this method never throws it
     */
    @Override
    public boolean setTransactionTimeout(int seconds) throws XAException {
        return false;
    }

    /**
     * Creates the failure of a refused call.
     *
     * @param message the driver's message
     * @param cause the SQL failure that caused the refusal, or {@code null}
     * @param errorCode the {@code XAException} error code
     * @return the failure, which the caller throws
     */
    final PGXAException fail(String message, SQLException cause, int errorCode) {
        return cause == null ? new PGXAException(message, errorCode)
                : new PGXAException(message, cause, errorCode);
    }
}