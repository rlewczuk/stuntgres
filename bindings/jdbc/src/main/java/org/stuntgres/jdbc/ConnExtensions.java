package org.stuntgres.jdbc;

import java.sql.Array;
import java.sql.SQLException;
import java.util.Collections;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.util.PGobject;

/**
 * Connection-level PGConnection methods and the defaults new statements inherit.
 * StmtCore copies the connection's current default fetch size and query timeout through
 * getDefaultFetchSize() and getQueryTimeout() when a statement is constructed.
 */
abstract class ConnExtensions extends ConnFactories {
    private static final List<String> PARAMETER_STATUS_NAMES = List.of(
            "server_version", "server_encoding", "client_encoding", "application_name",
            "DateStyle", "IntervalStyle", "TimeZone", "integer_datetimes",
            "standard_conforming_strings", "search_path", "session_authorization",
            "is_superuser", "default_transaction_read_only", "in_hot_standby",
            "scram_iterations");

    private final int backendPid;
    private int defaultFetchSize;
    private int prepareThreshold;
    private boolean adaptiveFetch;
    private int queryTimeout;
    private Map<String, String> parameterStatuses = Map.of();

    ConnExtensions(Properties info, String url) throws SQLException {
        super(info, url);
        defaultFetchSize = defaultRowFetchSize;
        prepareThreshold = defaultPrepareThreshold;
        adaptiveFetch = defaultAdaptiveFetch;
        queryTimeout = (int) (defaultQueryTimeoutMillis / 1000L);
        try {
            backendPid = pq().backendPid();
        } catch (PqException problem) {
            throw failure(problem);
        }
        lock.lock();
        try {
            parameterStatuses = readParameterStatuses();
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Array createArrayOf(String typeName, Object elements) throws SQLException {
        return arrayOf(typeName, elements);
    }

    @Override
    public void addDataType(String type, Class<? extends PGobject> klass)
            throws SQLException {
        lock.lock();
        try {
            checkOpen();
            customTypes.put(type, klass);
        } finally {
            lock.unlock();
        }
    }

    @Override
    @Deprecated
    public void addDataType(String type, String className) {
        try {
            addDataType(type, loadDatatype(className).asSubclass(PGobject.class));
        } catch (ClassNotFoundException | ClassCastException | SQLException problem) {
            throw new RuntimeException("Cannot register the type " + type, problem);
        }
    }

    @Override
    public int getBackendPID() {
        return backendPid;
    }

    @Override
    public void cancelQuery() throws SQLException {
        PqCancel handle = cancelHandle();
        if (handle == null) {
            return;
        }
        try {
            handle.cancel();
        } catch (PqException problem) {
            if (!isClosed()) {
                throw Errors.pq(problem);
            }
        }
    }

    @Override
    public String escapeIdentifier(String identifier) throws SQLException {
        lock.lock();
        try {
            try {
                return pq().escapeIdentifier(identifier);
            } catch (PqException problem) {
                throw failure(problem);
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public String escapeLiteral(String literal) throws SQLException {
        lock.lock();
        try {
            try {
                return pq().escapeLiteral(literal);
            } catch (PqException problem) {
                throw failure(problem);
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public PreferQueryMode getPreferQueryMode() {
        return PreferQueryMode.of(PGProperty.PREFER_QUERY_MODE.getOrDefault(info));
    }

    @Override
    public AutoSave getAutosave() {
        lock.lock();
        try {
            return autosave();
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setAutosave(AutoSave autoSave) {
        lock.lock();
        try {
            autosave(autoSave);
        } finally {
            lock.unlock();
        }
    }

    @Override
    public int getPrepareThreshold() {
        lock.lock();
        try {
            return prepareThreshold;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setPrepareThreshold(int threshold) {
        lock.lock();
        try {
            prepareThreshold = threshold;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public int getDefaultFetchSize() {
        lock.lock();
        try {
            return defaultFetchSize;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setDefaultFetchSize(int fetchSize) throws SQLException {
        if (fetchSize < 0) {
            throw Errors.invalidValue("fetchSize", fetchSize);
        }
        lock.lock();
        try {
            defaultFetchSize = fetchSize;
        } finally {
            lock.unlock();
        }
    }

    /** Returns the connection's current query timeout in seconds; zero means no timer. */
    @Override
    public int getQueryTimeout() {
        lock.lock();
        try {
            return queryTimeout;
        } finally {
            lock.unlock();
        }
    }

    /**
     * Stores the query timeout for statements created afterwards; existing statements
     * keep theirs. Zero disables the client timer.
     *
     * @param seconds the timeout in seconds
     * @throws SQLException when {@code seconds} is negative ({@code 22023})
     */
    @Override
    public void setQueryTimeout(int seconds) throws SQLException {
        if (seconds < 0) {
            throw Errors.invalidValue("queryTimeout", seconds);
        }
        lock.lock();
        try {
            queryTimeout = seconds;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public boolean getAdaptiveFetch() {
        lock.lock();
        try {
            return adaptiveFetch;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setAdaptiveFetch(boolean adaptiveFetch) {
        lock.lock();
        try {
            this.adaptiveFetch = adaptiveFetch;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Map<String, String> getParameterStatuses() {
        lock.lock();
        try {
            refreshParameterStatuses();
            return parameterStatuses;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public String getParameterStatus(String parameterName) {
        lock.lock();
        try {
            refreshParameterStatuses();
            return parameterStatuses.get(parameterName);
        } finally {
            lock.unlock();
        }
    }

    // The caller holds connection.lock. A PqException is mapped through failure(e);
    // the constructor rethrows the mapped SQLException, the refresh keeps the old map.
    private Map<String, String> readParameterStatuses() throws SQLException {
        PqConnection session = pq();
        Map<String, String> fresh = new HashMap<>(PARAMETER_STATUS_NAMES.size());
        try {
            for (String name : PARAMETER_STATUS_NAMES) {
                String value = session.parameterStatus(name);
                if (value != null) {
                    fresh.put(name, value);
                }
            }
        } catch (PqException problem) {
            throw failure(problem);
        }
        return Collections.unmodifiableMap(fresh);
    }

    // The caller holds connection.lock. This getter cannot throw, so a session that
    // ended mid-refresh keeps the last complete snapshot visible (pgjdbc behaviour).
    private void refreshParameterStatuses() {
        if (isClosed()) {
            return;
        }
        try {
            parameterStatuses = readParameterStatuses();
        } catch (SQLException sessionEnded) {
            // Keep the last complete snapshot.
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
    public boolean isWrapperFor(Class<?> iface) throws SQLException {
        return iface.isInstance(this);
    }
}