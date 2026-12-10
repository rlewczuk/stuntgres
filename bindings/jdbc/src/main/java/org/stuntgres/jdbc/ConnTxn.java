package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Savepoint;
import java.util.Locale;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.PqResult;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** JDBC autocommit, transaction boundaries, isolation/read-only options, savepoints and autosave. */
abstract class ConnTxn extends ConnCore {
    private static final int ATOMIC_AUTO_BEGIN = 1;
    private static final int AUTOSAVE_SAVEPOINT = 2;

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
    private static final String AUTOCOMMIT_MESSAGE =
            "Cannot use a savepoint in auto-commit mode.";

    private static final String SAVEPOINT_NAME = "STUNTGRES_AUTOSAVE";
    private static final String CREATE_SAVEPOINT = "SAVEPOINT " + SAVEPOINT_NAME;
    private static final String ROLLBACK_TO_SAVEPOINT =
            "ROLLBACK TO SAVEPOINT " + SAVEPOINT_NAME;
    private static final String RELEASE_SAVEPOINT = "RELEASE SAVEPOINT " + SAVEPOINT_NAME;
    private static final String[] SPECIAL_FIRST_WORDS = {
        "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "ABORT", "SAVEPOINT", "RELEASE",
        "PREPARE"
    };

    /** How the read-only flag affects the session and its transactions. */
    private enum ReadOnlyMode {
        IGNORE,
        TRANSACTION,
        ALWAYS,
    }

    // Parsed from the readOnlyMode property before any read-only setting is applied.
    private final ReadOnlyMode readOnlyMode;
    private final boolean cleanupSavepoints;

    // Guarded by the connection lock. Transaction state itself comes from pq.
    private boolean autoCommit = true;
    private boolean readOnly;
    // Never reset: unnamed savepoints are numbered monotonically per connection, starting at 1.
    private int savepointCount;
    private AutoSave autosave;

    ConnTxn(Properties info, String url) throws SQLException {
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
        autosave = AutoSave.of(PGProperty.AUTOSAVE.getOrDefault(info));
        cleanupSavepoints = PGProperty.CLEANUP_SAVEPOINTS.getBoolean(info);
    }

    @Override
    public boolean getAutoCommit() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return autoCommit;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setAutoCommit(boolean on) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit == on) {
                return;
            }
            if (on && transactionStatus() != TransactionStatus.IDLE) {
                execOwn("COMMIT");
                checkSession();
            }
            autoCommit = on;
            if (readOnly && readOnlyMode == ReadOnlyMode.ALWAYS) {
                execOwn(on ? SET_READ_ONLY : SET_READ_WRITE);
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void commit() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit) {
                throw new PSQLException("Cannot commit when autoCommit is enabled.",
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            if (transactionStatus() != TransactionStatus.IDLE) {
                // An aborted transaction may complete this COMMIT with a successful ROLLBACK.
                execOwn("COMMIT");
                checkSession();
            }
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void rollback() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit) {
                throw new PSQLException("Cannot rollback when autoCommit is enabled.",
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            if (transactionStatus() != TransactionStatus.IDLE) {
                execOwn("ROLLBACK");
                checkSession();
            }
        } finally {
            lock.unlock();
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
            applyReadOnly(flag, autoCommit);
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Savepoint setSavepoint() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit) {
                throw new PSQLException(AUTOCOMMIT_MESSAGE,
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            PSQLSavepoint savepoint = new PSQLSavepoint(++savepointCount);
            beginIfIdle();
            execOwn("SAVEPOINT " + savepoint.getPGName());
            return savepoint;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Savepoint setSavepoint(String name) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (autoCommit) {
                throw new PSQLException(AUTOCOMMIT_MESSAGE,
                        PSQLState.NO_ACTIVE_SQL_TRANSACTION);
            }
            PSQLSavepoint savepoint = new PSQLSavepoint(name);
            beginIfIdle();
            execOwn("SAVEPOINT " + savepoint.getPGName());
            return savepoint;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void rollback(Savepoint savepoint) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            PSQLSavepoint target = (PSQLSavepoint) savepoint;
            execOwn("ROLLBACK TO SAVEPOINT " + target.getPGName());
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void releaseSavepoint(Savepoint savepoint) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            PSQLSavepoint target = (PSQLSavepoint) savepoint;
            execOwn("RELEASE SAVEPOINT " + target.getPGName());
            target.invalidate();
        } finally {
            lock.unlock();
        }
    }

    // The caller holds connection.lock.
    AutoSave autosave() {
        return autosave;
    }

    // The caller holds connection.lock.
    void autosave(AutoSave value) {
        autosave = value;
    }

    @Override
    String beginSql() {
        return readOnly && readOnlyMode != ReadOnlyMode.IGNORE ? "BEGIN READ ONLY" : "BEGIN";
    }

    @Override
    int beginExecute(NativeStatement first, boolean atomic) throws SQLException {
        int token = 0;
        if ((!autoCommit || atomic) && transactionStatus() == TransactionStatus.IDLE) {
            execOwn(beginSql());
            token = autoCommit ? ATOMIC_AUTO_BEGIN : 0;
        }
        if (autosave != AutoSave.ALWAYS || autoCommit
                || transactionStatus() != TransactionStatus.INTRANS
                || isSpecialStatement(first.sql())) {
            return token;
        }
        execOwn(CREATE_SAVEPOINT);
        return token | AUTOSAVE_SAVEPOINT;
    }

    @Override
    void endExecute(int token, boolean failed) throws SQLException {
        // A later statement of a multi-statement call may have ended the transaction,
        // so the savepoint no longer exists.
        if ((token & AUTOSAVE_SAVEPOINT) != 0
                && transactionStatus() != TransactionStatus.IDLE) {
            if (failed) {
                execOwn(ROLLBACK_TO_SAVEPOINT);
            } else if (cleanupSavepoints) {
                execOwn(RELEASE_SAVEPOINT);
            }
        }
        if ((token & ATOMIC_AUTO_BEGIN) != 0) {
            // Only the backend knows whether the transaction failed or already ended.
            int status = transactionStatus();
            if (status == TransactionStatus.INTRANS) {
                execOwn("COMMIT");
            } else if (status == TransactionStatus.INERROR) {
                execOwn("ROLLBACK");
            }
        }
        super.endExecute(token, failed);
    }

    // Lock held. The flag is stored only after a successful send.
    private void applyReadOnly(boolean flag, boolean inAutoCommit) throws SQLException {
        if (readOnly != flag && readOnlyMode == ReadOnlyMode.ALWAYS && inAutoCommit) {
            execOwn(flag ? SET_READ_ONLY : SET_READ_WRITE);
        }
        readOnly = flag;
    }

    private void requireIdle(String message) throws SQLException {
        if (transactionStatus() != TransactionStatus.IDLE) {
            throw new PSQLException(message, PSQLState.ACTIVE_SQL_TRANSACTION);
        }
    }

    private void beginIfIdle() throws SQLException {
        if (transactionStatus() == TransactionStatus.IDLE) {
            execOwn(beginSql());
        }
    }

    private static String isolationName(int level) {
        return switch (level) {
            case Connection.TRANSACTION_READ_UNCOMMITTED -> "READ UNCOMMITTED";
            case Connection.TRANSACTION_READ_COMMITTED -> "READ COMMITTED";
            case Connection.TRANSACTION_REPEATABLE_READ -> "REPEATABLE READ";
            case Connection.TRANSACTION_SERIALIZABLE -> "SERIALIZABLE";
            default -> null;
        };
    }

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

    private static boolean isSpecialStatement(String sql) {
        int start = 0;
        while (start < sql.length() && isAsciiWhitespace(sql.charAt(start))) {
            start++;
        }
        int end = start;
        while (end < sql.length() && isAsciiLetter(sql.charAt(end))) {
            end++;
        }
        if (end == start) {
            return false;
        }
        for (String word : SPECIAL_FIRST_WORDS) {
            if (matchesAsciiIgnoreCase(sql, start, end, word)) {
                return true;
            }
        }
        return false;
    }

    private static boolean matchesAsciiIgnoreCase(String sql, int start, int end, String word) {
        if (end - start != word.length()) {
            return false;
        }
        for (int i = 0; i < word.length(); i++) {
            char actual = sql.charAt(start + i);
            if (actual >= 'a' && actual <= 'z') {
                actual -= 0x20;
            }
            if (actual != word.charAt(i)) {
                return false;
            }
        }
        return true;
    }

    private static boolean isAsciiWhitespace(char c) {
        return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
                || c == '\u000B';
    }

    private static boolean isAsciiLetter(char c) {
        return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z');
    }
}
