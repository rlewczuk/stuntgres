package org.stuntgres.ds;

import java.lang.reflect.Proxy;
import java.sql.Connection;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import javax.sql.ConnectionEvent;
import javax.sql.ConnectionEventListener;
import javax.sql.PooledConnection;
import javax.sql.StatementEventListener;
import org.stuntgres.PGConnection;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * A pooled connection that owns one physical connection and lends proxy handles for it
 * (JDBC-FEATURES 9.1). Listeners hear every explicit handle close and every fatal error.
 */
public class PGPooledConnection implements PooledConnection {
    private static final String[] FATAL_PREFIXES = {"08", "53", "57P01", "57P02", "57P03",
        "58", "60", "99", "F0", "XX"};

    private final List<ConnectionEventListener> listeners = new ArrayList<>();
    private Connection con;
    private ConnectionHandle last;
    private final boolean autoCommit;
    private final boolean isXA;

    /**
     * Creates a pooled connection.
     *
     * @param con the physical connection to own
     * @param autoCommit the autocommit value a new handle imposes, unless XA is enabled
     * @param isXA whether the handle refuses transaction control while an XA branch is
     *        active
     */
    public PGPooledConnection(Connection con, boolean autoCommit, boolean isXA) {
        this.con = con;
        this.autoCommit = autoCommit;
        this.isXA = isXA;
    }

    /**
     * Creates a non-XA pooled connection.
     *
     * @param con the physical connection to own
     * @param autoCommit the autocommit value a new handle imposes
     */
    public PGPooledConnection(Connection con, boolean autoCommit) {
        this(con, autoCommit, false);
    }

    /** {@inheritDoc} */
    @Override
    public Connection getConnection() throws SQLException {
        Connection physical = con;
        if (physical == null) {
            PSQLException e = new PSQLException(
                    "This pooled connection has already been closed.",
                    PSQLState.CONNECTION_DOES_NOT_EXIST);
            fireErrorAlways(e);
            throw e;
        }
        try {
            if (last != null) {
                last.closeAutomatically();
                if (!physical.getAutoCommit()) {
                    try {
                        physical.rollback();
                    } catch (SQLException ignored) {
                        // A rollback failure on reuse leaves the old handle closed anyway.
                    }
                }
                physical.clearWarnings();
            }
            if (!isXA) {
                physical.setAutoCommit(autoCommit);
            }
        } catch (SQLException e) {
            fireErrorAlways(e);
            throw e;
        }
        ConnectionHandle handle = new ConnectionHandle(this, physical, isXA);
        Connection proxy = (Connection) Proxy.newProxyInstance(
                PGPooledConnection.class.getClassLoader(),
                new Class<?>[] {Connection.class, PGConnection.class}, handle);
        last = handle;
        return proxy;
    }

    /** {@inheritDoc} */
    @Override
    public void close() throws SQLException {
        Connection physical = con;
        ConnectionHandle handle = last;
        if (handle != null) {
            handle.closeAutomatically();
            if (physical != null && !physical.isClosed() && !physical.getAutoCommit()) {
                try {
                    physical.rollback();
                } catch (SQLException ignored) {
                    // The pooled connection is closing; there is no caller to report to.
                }
            }
        }
        if (physical == null) {
            return;
        }
        try {
            physical.close();
        } finally {
            con = null;
            last = null;
        }
    }

    /** {@inheritDoc} */
    @Override
    public void addConnectionEventListener(ConnectionEventListener listener) {
        listeners.add(listener);
    }

    /** {@inheritDoc} */
    @Override
    public void removeConnectionEventListener(ConnectionEventListener listener) {
        listeners.remove(listener);
    }

    /** {@inheritDoc} */
    @Override
    public void addStatementEventListener(StatementEventListener listener) {
        // Statement events belong to POOL-02-STATEMENTS; they are never called here.
    }

    /** {@inheritDoc} */
    @Override
    public void removeStatementEventListener(StatementEventListener listener) {
        // Statement events belong to POOL-02-STATEMENTS; they are never called here.
    }

    /**
     * Creates the event delivered to the listeners.
     *
     * @param e the error, or {@code null} for a close event
     * @return the new event for this pooled connection
     */
    protected ConnectionEvent createConnectionEvent(SQLException e) {
        return e == null ? new ConnectionEvent(this) : new ConnectionEvent(this, e);
    }

    /** Tells every listener once that the current handle was closed. */
    protected final void fireConnectionClosed() {
        ConnectionEventListener[] snapshot =
                listeners.toArray(new ConnectionEventListener[0]);
        ConnectionEvent event = null;
        for (ConnectionEventListener listener : snapshot) {
            if (event == null) {
                event = createConnectionEvent(null);
            }
            listener.connectionClosed(event);
        }
    }

    /**
     * Delivers an error to every listener when its SQLState counts as fatal.
     *
     * @param e the error raised through a handle
     */
    protected final void fireConnectionError(SQLException e) {
        if (isFatalState(e.getSQLState())) {
            fireErrorAlways(e);
        }
    }

    /**
     * Returns the owned physical connection.
     *
     * @return the physical connection, or {@code null} after {@link #close()}
     */
    protected final Connection physical() {
        return con;
    }

    /**
     * Reports whether an XA branch is active. This class never has one; XA-02A overrides
     * the hook.
     *
     * @return always {@code false} here
     */
    protected boolean isXaBranchActive() {
        return false;
    }

    /**
     * Forgets a handle that has closed itself, so it is not reused or closed again.
     *
     * @param handle the handle that closed
     */
    void handleClosed(ConnectionHandle handle) {
        if (last == handle) {
            last = null;
        }
    }

    /** Delivers the error to every listener without filtering it. */
    private void fireErrorAlways(SQLException e) {
        ConnectionEventListener[] snapshot =
                listeners.toArray(new ConnectionEventListener[0]);
        ConnectionEvent event = null;
        for (ConnectionEventListener listener : snapshot) {
            if (event == null) {
                event = createConnectionEvent(e);
            }
            listener.connectionErrorOccurred(event);
        }
    }

    /** Returns whether a null or short SQLState, or one of the fatal prefixes, was given. */
    private static boolean isFatalState(String state) {
        if (state == null || state.length() < 2) {
            return true;
        }
        for (String prefix : FATAL_PREFIXES) {
            if (state.startsWith(prefix)) {
                return true;
            }
        }
        return false;
    }
}