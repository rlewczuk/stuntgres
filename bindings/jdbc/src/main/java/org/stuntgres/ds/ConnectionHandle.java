package org.stuntgres.ds;

import java.lang.reflect.InvocationHandler;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Statement;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The invocation handler behind a pooled connection handle. It forwards every call to the
 * physical connection, answers {@code isClosed} and {@code close} from its own mark, and
 * reports fatal SQL errors to the listeners of the owning pooled connection.
 */
final class ConnectionHandle implements InvocationHandler {
    private final PGPooledConnection owner;
    private Connection physical;
    private final boolean isXA;

    /**
     * Creates a handle for one physical connection.
     *
     * @param owner the pooled connection that hands out this handle
     * @param physical the physical connection that receives forwarded calls
     * @param isXA whether transaction control is refused while an XA branch is active
     */
    ConnectionHandle(PGPooledConnection owner, Connection physical, boolean isXA) {
        this.owner = owner;
        this.physical = physical;
        this.isXA = isXA;
    }

    /** {@inheritDoc} */
    @Override
    public Object invoke(Object proxy, Method method, Object[] args) throws Throwable {
        String name = method.getName();
        if (method.getDeclaringClass() == Object.class) {
            if (name.equals("toString")) {
                return "Pooled connection handle for " + physical;
            }
            if (name.equals("equals")) {
                return proxy == args[0];
            }
            if (name.equals("hashCode")) {
                return System.identityHashCode(proxy);
            }
        }
        if (name.equals("isClosed")) {
            return physical == null || physical.isClosed();
        }
        if (name.equals("close")) {
            return closeHandle();
        }
        if (physical == null || physical.isClosed()) {
            throw new PSQLException("Connection has been closed.",
                    PSQLState.CONNECTION_DOES_NOT_EXIST);
        }
        if (isXA && owner.isXaBranchActive()
                && (name.equals("commit") || name.equals("rollback")
                        || name.equals("setAutoCommit") || name.equals("setSavepoint"))) {
            throw new PSQLException(
                    "Transaction control is not allowed while an XA branch is active.",
                    PSQLState.OBJECT_NOT_IN_STATE);
        }
        try {
            Object result = method.invoke(physical, args);
            if (name.equals("createStatement") || name.equals("prepareStatement")
                    || name.equals("prepareCall")) {
                return StatementHandle.wrap(this, (Connection) proxy, (Statement) result);
            }
            return result;
        } catch (InvocationTargetException e) {
            Throwable target = e.getTargetException();
            if (target instanceof SQLException sqlException) {
                owner.fireConnectionError(sqlException);
            }
            throw target;
        }
    }

    /**
     * Forwards an error raised through one of this connection's statement handles to the
     * owning pooled connection, which delivers it to its listeners when the SQLState is
     * fatal (JDBC-FEATURES 9.1).
     *
     * @param e the error raised through a statement handle of this connection
     */
    void fireError(SQLException e) {
        owner.fireConnectionError(e);
    }

    /**
     * Marks the handle closed, rolls back an open transaction, clears warnings and fires
     * one close event. A rollback failure is rethrown after the event has fired.
     *
     * @return {@code null}, the value the proxy returns for {@code close()}
     * @throws SQLException when the rollback fails
     */
    private Object closeHandle() throws SQLException {
        if (physical == null) {
            return null;
        }
        SQLException failure = null;
        if (!physical.isClosed()) {
            if (!isXA && !physical.getAutoCommit()) {
                try {
                    physical.rollback();
                } catch (SQLException e) {
                    failure = e;
                }
            }
            physical.clearWarnings();
        }
        physical = null;
        owner.handleClosed(this);
        owner.fireConnectionClosed();
        if (failure != null) {
            throw failure;
        }
        return null;
    }

    /**
     * Forgets the physical connection without rollback, warning clearing or an event; the
     * owner has already disposed of the physical connection's state.
     */
    void closeAutomatically() {
        if (physical != null) {
            physical = null;
            owner.handleClosed(this);
        }
    }
}