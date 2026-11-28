package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.TransactionStatus;

/** JDBC autosave of one connection. */
abstract class ConnAutosave extends ConnSavepoints {
    private static final int AUTOSAVE_SAVEPOINT = 2;
    private static final String SAVEPOINT_NAME = "STUNTGRES_AUTOSAVE";
    private static final String CREATE_SAVEPOINT = "SAVEPOINT " + SAVEPOINT_NAME;
    private static final String ROLLBACK_TO_SAVEPOINT =
            "ROLLBACK TO SAVEPOINT " + SAVEPOINT_NAME;
    private static final String RELEASE_SAVEPOINT = "RELEASE SAVEPOINT " + SAVEPOINT_NAME;
    private static final String[] SPECIAL_FIRST_WORDS = {
        "BEGIN", "START", "COMMIT", "END", "ROLLBACK", "ABORT", "SAVEPOINT", "RELEASE",
        "PREPARE"
    };

    // Guarded by the connection lock; the 5.6 setter runs under it too.
    private AutoSave autosave;
    private final boolean cleanupSavepoints;

    ConnAutosave(Properties info, String url) throws SQLException {
        super(info, url);
        autosave = AutoSave.of(PGProperty.AUTOSAVE.getOrDefault(info));
        cleanupSavepoints = PGProperty.CLEANUP_SAVEPOINTS.getBoolean(info);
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
    int beginExecute(NativeStatement first, boolean atomic) throws SQLException {
        int token = super.beginExecute(first, atomic);
        if (autosave != AutoSave.ALWAYS || getAutoCommit()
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
        super.endExecute(token, failed);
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

    private int transactionStatus() throws SQLException {
        try {
            return pq().transactionStatus();
        } catch (PqException e) {
            throw failure(e);
        }
    }
}