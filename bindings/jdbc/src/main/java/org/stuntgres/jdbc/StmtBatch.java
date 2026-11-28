package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Statement batch state and the batch methods shared by every statement kind. Prepared
 * statements keep their own parameter copies in step with {@link #batch}.
 */
abstract class StmtBatch extends StmtCancel {
    private static final String[] NO_COLUMNS = new String[0];

    // Guarded by connection.lock. BATCH-02 (PsBatch) clears it together with its
    // parameter copies, so it is package-private and this class is its owner.
    final List<List<NativeStatement>> batch = new ArrayList<>();

    StmtBatch(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public void addBatch(String sql) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            List<NativeStatement> entry = parse(sql, false, NO_COLUMNS);
            if (entry.size() > 1) {
                throw new PSQLException("A batch entry must be a single statement.",
                        PSQLState.NOT_IMPLEMENTED);
            }
            batch.add(entry);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void clearBatch() throws SQLException {
        connection.lock.lock();
        try {
            batch.clear();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int[] executeBatch() throws SQLException {
        return narrow(executeLargeBatch());
    }

    @Override
    public long[] executeLargeBatch() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            try {
                if (batch.isEmpty()) {
                    closeResults();
                    return new long[0];
                }
                // A statement batch never captures generated keys. addBatch clears the
                // intent, but a keyed execution after it can set the intent again.
                keysRequested = false;
                return BatchRunner.run(this, batch, null);
            } finally {
                batch.clear();
            }
        } finally {
            connection.lock.unlock();
        }
    }

    /**
     * Narrows long update counts for {@link #executeBatch()}. BATCH-02 reuses it for the
     * prepared-statement batch.
     *
     * @param counts one count per batch entry
     * @return the same counts as int, with {@link Statement#SUCCESS_NO_INFO} above the int range
     */
    static int[] narrow(long[] counts) {
        int[] narrowed = new int[counts.length];
        for (int i = 0; i < counts.length; i++) {
            narrowed[i] = counts[i] > Integer.MAX_VALUE
                    ? Statement.SUCCESS_NO_INFO : (int) counts[i];
        }
        return narrowed;
    }
}