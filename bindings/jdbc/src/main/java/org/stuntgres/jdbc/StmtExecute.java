package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Implements the query and update result contracts for statement text. */
abstract class StmtExecute extends StmtRun {
    private static final String[] NO_RETURNING_COLUMNS = new String[0];

    StmtExecute(PgConnection connection, int type, int concurrency, int holdability) {
        super(connection, type, concurrency, holdability);
    }

    @Override
    public ResultSet executeQuery(String sql) throws SQLException {
        connection.lock.lock();
        try {
            runText(sql, NO_RETURNING_COLUMNS);
            if (results.isEmpty() || results.get(0).rows == null) {
                throw new PSQLException("No results were returned by the query.",
                        PSQLState.NO_DATA);
            }
            if (results.size() > 1) {
                throw new PSQLException("Multiple ResultSets were returned by the query.",
                        PSQLState.TOO_MANY_RESULTS);
            }
            return resultSet(0);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int executeUpdate(String sql) throws SQLException {
        long count = runUpdate(sql);
        return count > Integer.MAX_VALUE ? SUCCESS_NO_INFO : (int) count;
    }

    @Override
    public long executeLargeUpdate(String sql) throws SQLException {
        return runUpdate(sql);
    }

    private long runUpdate(String sql) throws SQLException {
        connection.lock.lock();
        try {
            runText(sql, NO_RETURNING_COLUMNS);
            int size = results.size();
            for (int i = 0; i < size; i++) {
                if (results.get(i).rows != null) {
                    throw new PSQLException("A result was returned when none was expected.",
                            PSQLState.TOO_MANY_RESULTS);
                }
            }
            return size == 0 ? 0 : results.get(0).count;
        } finally {
            connection.lock.unlock();
        }
    }
}
