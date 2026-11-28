package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.ParamValue;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Prepared-statement batches (JDBC-CORE 8.2) and the generated keys cursor of a prepared
 * statement (JDBC-CORE 8.3). PsBatch owns the prepared key cursor because the StmtKeys
 * hooks run only for the ordinary Statement String forms; the capture is retired before
 * every prepared execution and on close.
 */
abstract class PsBatch extends PsObjectSetters {
    private static final ResultData EMPTY_KEYS =
            new MemoryResultData(new String[0], new int[0], List.of());

    // Guarded by connection.lock and kept in step with the inherited batch list.
    private final List<ParamValue[]> batchParameters = new ArrayList<>();
    private PgResultSet capturedKeys;

    PsBatch(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }

    @Override
    public void addBatch() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (statements.size() > 1) {
                throw new PSQLException("A batch entry must be a single statement.",
                        PSQLState.NOT_IMPLEMENTED);
            }
            checkParameters();
            batch.add(statements);
            batchParameters.add(parameters.clone());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void clearBatch() throws SQLException {
        connection.lock.lock();
        try {
            batch.clear();
            batchParameters.clear();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public long[] executeLargeBatch() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            try {
                retireKeys();
                if (batch.isEmpty()) {
                    closeResults();
                    return new long[0];
                }
                // A prepared batch keeps keysRequested so each entry captures its keys.
                return BatchRunner.run(this, batch, batchParameters);
            } finally {
                batch.clear();
                batchParameters.clear();
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean execute() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            retireKeys();
            return super.execute();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public ResultSet executeQuery() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            retireKeys();
            return super.executeQuery();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int executeUpdate() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            retireKeys();
            return super.executeUpdate();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public long executeLargeUpdate() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            retireKeys();
            return super.executeLargeUpdate();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public ResultSet getGeneratedKeys() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (keyParts.isEmpty()) {
                return keyCursor(EMPTY_KEYS);
            }
            if (capturedKeys == null) {
                capturedKeys = keyCursor(new PqResultData(keyParts));
            }
            return capturedKeys;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void close() throws SQLException {
        connection.lock.lock();
        try {
            try {
                super.close();
            } finally {
                retireKeys();
            }
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock; a keys cursor is not a closeOnCompletion dependent.
    private void retireKeys() throws SQLException {
        PgResultSet old = capturedKeys;
        if (old != null) {
            capturedKeys = null;
            old.close();
        }
        keyParts.clear();
    }

    // The caller holds connection.lock; empty cursors share immutable data but not identity.
    private PgResultSet keyCursor(ResultData data) {
        return new PgResultSet(this, connection, data, ResultSet.TYPE_SCROLL_INSENSITIVE,
                ResultSet.CONCUR_READ_ONLY, resultSetHoldability, 0, maxFieldSize);
    }
}