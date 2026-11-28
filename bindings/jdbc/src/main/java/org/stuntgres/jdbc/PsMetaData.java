package org.stuntgres.jdbc;

import java.sql.ParameterMetaData;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.core.Oid;
import org.stuntgres.core.ParamValue;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;

/** Describes a prepared statement before execution (design section 9.3). */
abstract class PsMetaData extends PsBatch {
    private static final int[] NO_OIDS = new int[0];

    PsMetaData(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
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
            if (isError(prepared.status())) {
                throw Errors.server(prepared, connection.logServerErrorDetail());
            }
            PqResult description = pq.describePrepared("");
            if (isError(description.status())) {
                throw Errors.server(description, connection.logServerErrorDetail());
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

    private static boolean isError(int status) {
        return status == ExecStatus.FATAL_ERROR || status == ExecStatus.NONFATAL_ERROR
                || status == ExecStatus.BAD_RESPONSE;
    }
}