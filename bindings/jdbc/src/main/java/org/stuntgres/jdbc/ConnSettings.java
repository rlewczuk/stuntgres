package org.stuntgres.jdbc;

import java.sql.ClientInfoStatus;
import java.sql.ResultSet;
import java.sql.SQLClientInfoException;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.concurrent.Executor;
import org.stuntgres.core.JdbcEscapes;
import org.stuntgres.core.NativeSql;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLState;

/** Connection-local settings, validity, abort and stored network timeout. */
abstract class ConnSettings extends ConnTxn {
    private int holdability = ResultSet.CLOSE_CURSORS_AT_COMMIT;
    private String catalog;
    private Map<String, Class<?>> typeMap = new HashMap<>();
    private volatile boolean aborted;   // Set by abort before its task; seen by isClosed().
    private int networkTimeout;         // Guarded by lock.

    ConnSettings(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public String getCatalog() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (catalog == null) {
                PqResult result = execOwn("SELECT pg_catalog.current_database()");
                if (result.rowCount() > 0) {
                    catalog = result.string(0, 0);
                }
            }
            return catalog;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setCatalog(String catalog) throws SQLException {
        lock.lock();
        try {
            checkOpen();
        } finally {
            lock.unlock();
        }
    }

    @Override
    public String getSchema() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            PqResult result = execOwn("SELECT pg_catalog.current_schema()");
            return result.rowCount() > 0 ? result.string(0, 0) : null;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setSchema(String schema) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (schema == null) {
                execOwn("SET SESSION search_path TO DEFAULT");
                return;
            }
            String literal;
            try {
                literal = pq().escapeLiteral(schema);
            } catch (PqException e) {
                throw failure(e);
            }
            execOwn("SET SESSION search_path TO " + literal);
        } finally {
            lock.unlock();
        }
    }

    @Override
    public String getClientInfo(String name) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (!"ApplicationName".equals(name)) {
                return null;
            }
            try {
                return pq().parameterStatus("application_name");
            } catch (PqException e) {
                throw failure(e);
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Properties getClientInfo() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            String applicationName;
            try {
                applicationName = pq().parameterStatus("application_name");
            } catch (PqException e) {
                throw failure(e);
            }
            Properties info = new Properties();
            info.setProperty("ApplicationName", applicationName == null ? "" : applicationName);
            return info;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setClientInfo(String name, String value) throws SQLClientInfoException {
        lock.lock();
        try {
            try {
                checkOpen();
                if ("ApplicationName".equals(name)) {
                    String text = value == null ? "" : value;
                    String literal;
                    try {
                        literal = pq().escapeLiteral(text);
                    } catch (PqException e) {
                        throw failure(e);
                    }
                    execOwn("SET application_name = " + literal);
                } else {
                    addWarning(new SQLWarning("ClientInfo property not supported.",
                            PSQLState.NOT_IMPLEMENTED.getState()));
                }
            } catch (SQLException cause) {
                Map<String, ClientInfoStatus> failures = new HashMap<>();
                failures.put(name, ClientInfoStatus.REASON_UNKNOWN);
                throw new SQLClientInfoException(cause.getMessage(), cause.getSQLState(),
                        failures, cause);
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setClientInfo(Properties properties) throws SQLClientInfoException {
        lock.lock();
        try {
            try {
                checkOpen();
            } catch (SQLException cause) {
                Map<String, ClientInfoStatus> failures = new HashMap<>();
                if (properties != null) {
                    for (String name : properties.stringPropertyNames()) {
                        failures.put(name, ClientInfoStatus.REASON_UNKNOWN);
                    }
                }
                throw new SQLClientInfoException(cause.getMessage(), cause.getSQLState(),
                        failures, cause);
            }
            if (properties == null || properties.isEmpty()) {
                return;
            }
            String applicationName = properties.getProperty("ApplicationName");
            if (applicationName != null) {
                setClientInfo("ApplicationName", applicationName);
            }
            for (String name : properties.stringPropertyNames()) {
                if (!"ApplicationName".equals(name)) {
                    addWarning(new SQLWarning("ClientInfo property not supported.",
                            PSQLState.NOT_IMPLEMENTED.getState()));
                }
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Map<String, Class<?>> getTypeMap() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return typeMap;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setTypeMap(Map<String, Class<?>> typeMap) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            this.typeMap = typeMap;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public int getHoldability() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return holdability;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setHoldability(int holdability) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (holdability != ResultSet.CLOSE_CURSORS_AT_COMMIT
                    && holdability != ResultSet.HOLD_CURSORS_OVER_COMMIT) {
                throw Errors.invalidValue("holdability", holdability);
            }
            this.holdability = holdability;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public String nativeSQL(String sql) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            boolean scs = standardConformingStrings();
            String text = JdbcEscapes.replace(sql, scs);
            List<NativeStatement> statements =
                    NativeSql.parse(text, scs, true, new String[0], true);
            StringBuilder out = new StringBuilder();
            for (int i = 0; i < statements.size(); i++) {
                if (i > 0) {
                    out.append(';');
                }
                out.append(statements.get(i).sql());
            }
            return out.toString();
        } finally {
            lock.unlock();
        }
    }

    @Override
    public boolean isClosed() {
        return aborted || super.isClosed();
    }

    @Override
    public boolean isValid(int timeout) throws SQLException {
        if (timeout < 0) {
            throw Errors.invalidValue("timeout", timeout);
        }
        if (isClosed()) {
            return false;
        }
        lock.lock();
        try {
            if (isClosed()) {
                return false;
            }
            Object armed = timeout > 0
                    ? CancelTimer.schedule(this::cancelQuietly, timeout * 1000L) : null;
            try {
                PqResult result = pq().exec("");
                if (result.status() == ExecStatus.EMPTY_QUERY) {
                    return true;
                }
                return result.status() == ExecStatus.FATAL_ERROR
                        && "25P02".equals(result.sqlState());
            } catch (PqException | SQLException broken) {
                return false;
            } finally {
                if (armed != null) {
                    CancelTimer.cancel(armed);
                }
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void abort(Executor executor) throws SQLException {
        if (executor == null) {
            throw new SQLException("executor is null");
        }
        if (isClosed()) {
            return;
        }
        aborted = true;
        executor.execute(this::abortNow);
    }

    @Override
    public void setNetworkTimeout(Executor executor, int milliseconds) throws SQLException {
        lock.lock();
        try {
            if (isClosed()) {
                throw Errors.closedConnection();
            }
            if (milliseconds < 0) {
                throw Errors.invalidValue("networkTimeout", milliseconds);
            }
            networkTimeout = milliseconds;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public int getNetworkTimeout() throws SQLException {
        lock.lock();
        try {
            if (isClosed()) {
                throw Errors.closedConnection();
            }
            return networkTimeout;
        } finally {
            lock.unlock();
        }
    }

    private void cancelQuietly() {
        PqCancel handle = cancelHandle();
        if (handle == null) {
            return;
        }
        try {
            handle.cancel();
        } catch (PqException ignored) {
            // A failed cancel leaves the command to its own end; there is no caller to tell.
        }
    }

    private void abortNow() {
        cancelQuietly();
        try {
            close();
        } catch (SQLException ignored) {
            // The session is abandoned; a Runnable has no caller to report the close to.
        }
    }
}