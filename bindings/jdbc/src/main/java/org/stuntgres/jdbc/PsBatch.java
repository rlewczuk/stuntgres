package org.stuntgres.jdbc;

import java.sql.ParameterMetaData;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.core.Oid;
import org.stuntgres.core.ParamValue;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Prepared-statement batches and pre-execution metadata description.
 */
abstract class PsBatch extends PsCore {
    private static final int[] NO_OIDS = new int[0];

    // Guarded by connection.lock and kept in step with the inherited batch list.
    private final List<ParamValue[]> batchParameters = new ArrayList<>();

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
    public ResultSetMetaData getMetaData() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            ResultSetMetaData current = currentMetadata();
            if (current != null) {
                return current;
            }
            if (statements.isEmpty()) {
                return null;
            }
            PqResult description = describe(0);
            if (description.columnCount() == 0) {
                return null;
            }
            return new PgResultSetMetaData(connection, new PqResultData(description));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public ParameterMetaData getParameterMetaData() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            int[] oids = parameters.length == 0 ? NO_OIDS : new int[parameters.length];
            int offset = 0;
            for (int index = 0; index < statements.size(); index++) {
                int count = statements.get(index).parameterCount();
                if (count > 0) {
                    PqResult description = describe(index);
                    for (int i = 0; i < count; i++) {
                        oids[offset + i] = description.parameterType(i);
                    }
                }
                offset += count;
            }
            return new PgParameterMetaData(connection, oids);
        } finally {
            connection.lock.unlock();
        }
    }

    private ResultSetMetaData currentMetadata() throws SQLException {
        if (resultIndex < 0 || resultIndex >= results.size()) {
            return null;
        }
        StmtResult current = results.get(resultIndex);
        if (current.rows == null) {
            return null;
        }
        if (current.resultSet == null) {
            return new PgResultSetMetaData(connection, current.rows);
        }
        return current.resultSet.isClosed() ? null : current.resultSet.getMetaData();
    }

    private PqResult describe(int statementIndex) throws SQLException {
        NativeStatement statement = statements.get(statementIndex);
        int[] oids = parameterOids(statementIndex);
        PqConnection pq = connection.pq();
        try {
            PqResult prepared = pq.prepare("", statement.sql(), oids);
            if (isErrorStatus(prepared.status())) {
                throw connection.serverError(prepared);
            }
            PqResult description = pq.describePrepared("");
            if (isErrorStatus(description.status())) {
                throw connection.serverError(description);
            }
            return description;
        } catch (PqException e) {
            throw connection.failure(e);
        }
    }

    private int[] parameterOids(int statementIndex) {
        int count = statements.get(statementIndex).parameterCount();
        if (count == 0) {
            return NO_OIDS;
        }
        int offset = 0;
        for (int index = 0; index < statementIndex; index++) {
            offset += statements.get(index).parameterCount();
        }
        int[] oids = new int[count];
        for (int i = 0; i < count; i++) {
            ParamValue value = parameters[offset + i];
            oids[i] = value == null ? Oid.UNSPECIFIED : value.oid();
        }
        return oids;
    }
}