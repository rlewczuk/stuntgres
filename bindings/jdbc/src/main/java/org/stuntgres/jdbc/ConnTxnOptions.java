package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.SQLException;
import java.util.Locale;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** JDBC transaction isolation level and read-only settings. */
abstract class ConnTxnOptions extends ConnTxn {
    private static final String SHOW_ISOLATION = "SHOW TRANSACTION ISOLATION LEVEL";
    private static final String SET_ISOLATION =
            "SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL ";
    private static final String SET_READ_ONLY =
            "SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY";
    private static final String SET_READ_WRITE =
            "SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE";
    private static final String ISOLATION_IN_TRANSACTION =
            "Cannot change the transaction isolation level in the middle of a transaction.";
    private static final String READ_ONLY_IN_TRANSACTION =
            "Cannot change the read-only property in the middle of a transaction.";

    /** How the read-only flag affects the session and its transactions. */
    private enum ReadOnlyMode {
        IGNORE,
        TRANSACTION,
        ALWAYS,
    }

    // Parsed from the readOnlyMode property before any read-only setting is applied.
    private final ReadOnlyMode readOnlyMode;

    // Guarded by the connection lock.
    private boolean readOnly;

    ConnTxnOptions(Properties info, String url) throws SQLException {
        super(info, url);
        readOnlyMode = parseReadOnlyMode(PGProperty.READ_ONLY_MODE.getOrDefault(info));
        if (PGProperty.READ_ONLY.getBoolean(info)) {
            try {
                lock.lock();
                try {
                    // Autocommit is necessarily on at construction, so no re-entrant query.
                    applyReadOnly(true, true);
                } finally {
                    lock.unlock();
                }
            } catch (Throwable failure) {
                closeAfterFailure(failure);
                throw failure;
            }
        }
    }

    @Override
    public int getTransactionIsolation() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            PqResult result = queryOwn(SHOW_ISOLATION);
            if (result.rowCount() == 0 || result.isNull(0, 0)) {
                throw new PSQLException(
                        "SHOW TRANSACTION ISOLATION LEVEL returned no isolation level.",
                        PSQLState.UNEXPECTED_ERROR);
            }
            return isolationConstant(result.string(0, 0));
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setTransactionIsolation(int level) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            requireIdle(ISOLATION_IN_TRANSACTION);
            String name = isolationName(level);
            if (name == null) {
                throw new PSQLException(
                        "Transaction isolation level " + level + " is not supported.",
                        PSQLState.NOT_IMPLEMENTED);
            }
            execOwn(SET_ISOLATION + name);
        } finally {
            lock.unlock();
        }
    }

    @Override
    public boolean isReadOnly() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return readOnly;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setReadOnly(boolean flag) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            requireIdle(READ_ONLY_IN_TRANSACTION);
            applyReadOnly(flag, getAutoCommit());
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setAutoCommit(boolean on) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (getAutoCommit() == on) {
                return;
            }
            super.setAutoCommit(on);
            if (readOnly && readOnlyMode == ReadOnlyMode.ALWAYS) {
                execOwn(on ? SET_READ_ONLY : SET_READ_WRITE);
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    String beginSql() {
        return readOnly && readOnlyMode != ReadOnlyMode.IGNORE ? "BEGIN READ ONLY" : "BEGIN";
    }

    /**
     * Applies a read-only flag, sending the session setting when the mode and the
     * current autocommit state make it visible to the next transaction.
     *
     * @param flag the requested setting
     * @param inAutoCommit whether autocommit is on at the call site
     * @throws SQLException when the session setting cannot be sent
     */
    // Lock held. The flag is stored only after a successful send.
    private void applyReadOnly(boolean flag, boolean inAutoCommit) throws SQLException {
        if (readOnly != flag && readOnlyMode == ReadOnlyMode.ALWAYS && inAutoCommit) {
            execOwn(flag ? SET_READ_ONLY : SET_READ_WRITE);
        }
        readOnly = flag;
    }

    /**
     * Requires that no transaction is open.
     *
     * @param message the text for the raised exception
     * @throws SQLException with {@link PSQLState#ACTIVE_SQL_TRANSACTION} when one is open
     */
    private void requireIdle(String message) throws SQLException {
        if (transactionStatus() != TransactionStatus.IDLE) {
            throw new PSQLException(message, PSQLState.ACTIVE_SQL_TRANSACTION);
        }
    }

    /**
     * Returns the backend transaction status.
     *
     * @return the status
     * @throws SQLException when the connection cannot report it
     */
    private int transactionStatus() throws SQLException {
        try {
            return pq().transactionStatus();
        } catch (PqException e) {
            throw failure(e);
        }
    }

    /**
     * Returns the SQL name of an isolation level.
     *
     * @param level the JDBC constant
     * @return the upper-case name, or null for an unsupported level
     */
    private static String isolationName(int level) {
        return switch (level) {
            case Connection.TRANSACTION_READ_UNCOMMITTED -> "READ UNCOMMITTED";
            case Connection.TRANSACTION_READ_COMMITTED -> "READ COMMITTED";
            case Connection.TRANSACTION_REPEATABLE_READ -> "REPEATABLE READ";
            case Connection.TRANSACTION_SERIALIZABLE -> "SERIALIZABLE";
            default -> null;
        };
    }

    /**
     * Returns the JDBC constant for a server isolation name.
     *
     * @param text the text returned by the backend
     * @return the JDBC constant
     * @throws PSQLException when the name is not one of the four levels
     */
    private static int isolationConstant(String text) throws PSQLException {
        return switch (text.toUpperCase(Locale.US)) {
            case "READ UNCOMMITTED" -> Connection.TRANSACTION_READ_UNCOMMITTED;
            case "READ COMMITTED" -> Connection.TRANSACTION_READ_COMMITTED;
            case "REPEATABLE READ" -> Connection.TRANSACTION_REPEATABLE_READ;
            case "SERIALIZABLE" -> Connection.TRANSACTION_SERIALIZABLE;
            default -> throw new PSQLException(
                    "Unknown transaction isolation level: " + text + ".",
                    PSQLState.UNEXPECTED_ERROR);
        };
    }

    /**
     * Parses the readOnlyMode property.
     *
     * @param value the property value, or null
     * @return the matching mode; {@link ReadOnlyMode#TRANSACTION} otherwise
     */
    private static ReadOnlyMode parseReadOnlyMode(String value) {
        if (value == null) {
            return ReadOnlyMode.TRANSACTION;
        }
        return switch (value.toLowerCase(Locale.US)) {
            case "ignore" -> ReadOnlyMode.IGNORE;
            case "always" -> ReadOnlyMode.ALWAYS;
            default -> ReadOnlyMode.TRANSACTION;
        };
    }

    /**
     * Closes the session after a construction failure without the public overrides.
     *
     * @param primary the failure to rethrow
     */
    private void closeAfterFailure(Throwable primary) {
        try {
            super.close();
        } catch (Throwable cleanup) {
            if (cleanup != primary) {
                primary.addSuppressed(cleanup);
            }
        }
    }
}