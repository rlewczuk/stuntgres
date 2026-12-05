package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.TimeZone;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.Consumer;
import org.stuntgres.PGProperty;
import org.stuntgres.core.ConninfoBuilder;
import org.stuntgres.pq.ConnStatus;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqNotice;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PGobject;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Owns one pq session and the lock shared by its JDBC objects. */
abstract class ConnCore implements Connection {
    private static final String DATATYPE_PREFIX = "datatype.";

    final ReentrantLock lock = new ReentrantLock();
    final Properties info;
    final String url;
    final int defaultRowFetchSize;
    final long defaultQueryTimeoutMillis;
    final int defaultPrepareThreshold;
    final boolean defaultAdaptiveFetch;
    final Map<String, Class<? extends PGobject>> customTypes = new HashMap<>();
    final Map<Long, ColumnInfo> columnInfo = new HashMap<>();

    // Guarded by lock. Names the prepared statement and portal of one sliced fetch; the
    // first pair is 1.
    long portalSequence = 1;

    // Session and warnings are lock-held. The flag and cancel handle also have free readers.
    private PqConnection connection;
    private volatile PqCancel cancel;
    private volatile boolean closed;
    private SQLWarning warnings;
    private SQLWarning warningTail;
    private SQLException transactionFailure;

    ConnCore(Properties info, String url) throws SQLException {
        this.info = info;
        this.url = url;
        String conninfo = ConninfoBuilder.build(info, TimeZone.getDefault());
        int seconds = PGProperty.LOGIN_TIMEOUT.getOrNull(info) == null
            ? DriverManager.getLoginTimeout() : PGProperty.LOGIN_TIMEOUT.getInt(info);
        defaultRowFetchSize = PGProperty.DEFAULT_ROW_FETCH_SIZE.getInt(info);
        defaultQueryTimeoutMillis = PGProperty.QUERY_TIMEOUT.getInt(info) * 1000L;
        defaultPrepareThreshold = PGProperty.PREPARE_THRESHOLD.getInt(info);
        defaultAdaptiveFetch = PGProperty.ADAPTIVE_FETCH.getBoolean(info);

        PqConnection opened;
        try {
            opened = PqConnection.connect(conninfo, seconds * 1000L);
        } catch (PqException failure) {
            throw Errors.pq(failure);
        }

        PqCancel acquired = null;
        try {
            acquired = PqCancel.of(opened);
            registerCustomTypes();
        } catch (PqException failure) {
            retire(acquired, opened, failure);
            throw Errors.pq(failure);
        } catch (Throwable failure) {
            retire(acquired, opened, failure);
            throw failure;
        }
        connection = opened;
        cancel = acquired;
    }

    private void registerCustomTypes() throws SQLException {
        for (String property : info.stringPropertyNames()) {
            if (!property.startsWith(DATATYPE_PREFIX)) {
                continue;
            }
            String className = info.getProperty(property);
            Class<?> type;
            try {
                type = loadDatatype(className);
            } catch (ClassNotFoundException missing) {
                throw Errors.invalidValue(property, className);
            }
            Class<? extends PGobject> subtype;
            try {
                subtype = type.asSubclass(PGobject.class);
            } catch (ClassCastException wrongType) {
                throw Errors.invalidValue(property, className);
            }
            customTypes.put(property.substring(DATATYPE_PREFIX.length()), subtype);
        }
    }

    private static Class<?> loadDatatype(String className) throws ClassNotFoundException {
        try {
            return Class.forName(className, false, ConnCore.class.getClassLoader());
        } catch (ClassNotFoundException missing) {
            return Class.forName(className, false, Thread.currentThread().getContextClassLoader());
        }
    }

    final PqConnection pq() throws SQLException {
        checkOpen();
        return connection;
    }

    final void checkOpen() throws SQLException {
        if (closed) {
            throw Errors.closedConnection();
        }
    }

    final PqCancel cancelHandle() {
        return cancel;
    }

    final boolean logServerErrorDetail() {
        return PGProperty.LOG_SERVER_ERROR_DETAIL.getBoolean(info);
    }

    // The caller holds lock and has collected the completed backend result.
    final PSQLException serverError(PqResult result) {
        PSQLException error = Errors.server(result, logServerErrorDetail());
        observeServerError(error);
        return error;
    }

    // The caller holds lock; COPY may need to drain results after mapping the error.
    final void observeServerError(PSQLException error) {
        if (error.getServerErrorMessage() == null) {
            return;
        }
        if (PSQLState.IN_FAILED_SQL_TRANSACTION.getState().equals(error.getSQLState())) {
            if (transactionFailure != null) {
                error.initCause(transactionFailure);
            }
        } else if (transactionFailure == null
                && observedTransactionStatus() == TransactionStatus.INERROR) {
            transactionFailure = error;
        }
    }

    // The caller holds lock and has completed a SQL command.
    final void clearTransactionFailureIfRecovered() {
        if (transactionFailure != null) {
            int status = observedTransactionStatus();
            if (status == TransactionStatus.IDLE || status == TransactionStatus.INTRANS) {
                transactionFailure = null;
            }
        }
    }

    private int observedTransactionStatus() {
        if (connection != null) {
            try {
                return connection.transactionStatus();
            } catch (PqException ignored) {
                // A supplementary status read must not replace the command outcome.
            }
        }
        return TransactionStatus.UNKNOWN;
    }

    final void addWarning(SQLWarning warning) {
        if (warningTail == null) {
            warnings = warning;
        } else {
            warningTail.setNextWarning(warning);
        }
        SQLWarning tail = warning;
        for (SQLWarning next; (next = tail.getNextWarning()) != null;) {
            tail = next;
        }
        warningTail = tail;
    }

    final void drainNotices(Consumer<SQLWarning> sink) throws SQLException {
        // A queued close stops new work, but this lock still protects the admitted operation.
        PqConnection current = connection;
        if (current == null || current.isClosed()) {
            throw Errors.closedConnection();
        }
        List<PqNotice> notices;
        try {
            notices = current.takeNotices();
        } catch (PqException e) {
            throw failure(e);
        }
        for (PqNotice notice : notices) {
            sink.accept(Errors.warning(notice));
        }
    }

    final SQLException failure(PqException e) {
        SQLException mapped = Errors.pq(e);
        try {
            // A closer may have set the flag while still waiting for this lock.
            PqConnection current = connection;
            if (current != null && !current.isClosed() && current.status() == ConnStatus.BAD) {
                closed = true;
                retireSession(mapped);
            }
        } catch (Throwable secondary) {
            suppress(mapped, secondary);
        }
        return mapped;
    }

    // The caller holds lock; a null statement selects the connection warning chain.
    final SQLException failureWithNotices(PqException e, StmtCore statement) {
        Throwable noticeFailure = null;
        try {
            // Capture the sink and drain before mapping can retire a bad session.
            drainNotices(statement == null ? this::addWarning : statement::addWarning);
        } catch (Throwable secondary) {
            noticeFailure = secondary;
        }
        SQLException primary = failure(e);
        if (noticeFailure != null) {
            suppress(primary, noticeFailure);
        }
        return primary;
    }

    @Override
    public boolean isClosed() {
        return closed;
    }

    @Override
    public void close() throws SQLException {
        closed = true;
        lock.lock();
        try {
            retireSession(null);
        } finally {
            lock.unlock();
        }
    }

    // Detach under the lock before releasing either wrapper.
    private void retireSession(Throwable primary) {
        transactionFailure = null;
        PqConnection current = connection;
        if (current != null) {
            PqCancel handle = cancel;
            cancel = null;
            connection = null;
            retire(handle, current, primary);
        }
    }

    private static void retire(PqCancel handle, PqConnection current, Throwable primary) {
        Throwable earlier = primary;
        try {
            if (handle != null) {
                handle.close();
            }
        } catch (Throwable failure) {
            if (earlier == null) {
                earlier = failure;
                throw failure;
            }
            suppress(earlier, failure);
        } finally {
            try {
                current.close();
            } catch (Throwable failure) {
                if (earlier == null) {
                    throw failure;
                }
                suppress(earlier, failure);
            }
        }
    }

    private static void suppress(Throwable primary, Throwable secondary) {
        if (primary != secondary) {
            try {
                primary.addSuppressed(secondary);
            } catch (Throwable ignored) {
                // Even recording a secondary failure must not replace the primary.
            }
        }
    }

    @Override
    public SQLWarning getWarnings() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return warnings;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void clearWarnings() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            warnings = null;
            warningTail = null;
        } finally {
            lock.unlock();
        }
    }
}
