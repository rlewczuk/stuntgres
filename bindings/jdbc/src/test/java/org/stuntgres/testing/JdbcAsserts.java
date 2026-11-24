package org.stuntgres.testing;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.function.Executable;

/** SQLState assertions and JDBC helpers that leave the caller's connection open. */
public final class JdbcAsserts {
    private JdbcAsserts() {
    }

    /**
     * Asserts that an action throws a {@link SQLException} with the exact SQLState.
     *
     * @param sqlState the expected SQLState
     * @param action the action to execute once
     * @return the original exception, which may be a subclass of {@code SQLException}
     * @throws AssertionError if the action does not throw a matching exception
     */
    public static SQLException assertSqlState(String sqlState, Executable action) {
        return checkSqlState(null, sqlState, action);
    }

    /**
     * Asserts that an action throws an exception with the exact class and SQLState.
     *
     * @param <T> the expected exception type
     * @param type the expected concrete class, not a superclass
     * @param sqlState the expected SQLState
     * @param action the action to execute once
     * @return the original exception
     * @throws AssertionError if the action does not throw a matching exception
     */
    public static <T extends SQLException> T assertSqlState(Class<T> type, String sqlState,
        Executable action) {
        return type.cast(checkSqlState(type, sqlState, action));
    }

    private static SQLException checkSqlState(Class<? extends SQLException> type, String sqlState,
        Executable action) {
        Throwable thrown = null;
        try {
            action.execute();
        } catch (Throwable failure) {
            thrown = failure;
        }

        SQLException exception = thrown instanceof SQLException sqlException ? sqlException : null;
        String actualState = exception == null ? null : exception.getSQLState();
        if (exception != null && (type == null || exception.getClass() == type)
            && Objects.equals(sqlState, actualState)) {
            return exception;
        }

        String expectedClass = type == null ? "" : " and class=" + type.getName();
        String actualClass = thrown == null ? "<none>" : thrown.getClass().getName();
        String actualMessage = thrown == null ? null : thrown.getMessage();
        String noException = thrown == null ? "no exception was thrown; " : "";
        throw new AssertionError("Expected SQLState=" + Objects.toString(sqlState, "<none>")
            + expectedClass + "; actual: " + noException + "class=" + actualClass
            + ", SQLState=" + Objects.toString(actualState, "<none>")
            + ", message=" + Objects.toString(actualMessage, "<none>"), thrown);
    }

    /**
     * Executes each SQL string in order using a fresh statement.
     *
     * @param connection the caller-owned connection
     * @param statements the SQL strings to execute unchanged
     * @throws SQLException if JDBC execution or resource handling fails
     */
    public static void update(Connection connection, String... statements) throws SQLException {
        for (String sql : statements) {
            try (Statement statement = connection.createStatement()) {
                statement.execute(sql);
            }
        }
    }

    /**
     * Reads the first column of the first query row.
     *
     * @param connection the caller-owned connection
     * @param sql the query to execute unchanged
     * @return the first cell as a string, or {@code null} for SQL NULL
     * @throws AssertionError if the query has no first row
     * @throws SQLException if JDBC execution or resource handling fails
     */
    public static String queryString(Connection connection, String sql) throws SQLException {
        try (Statement statement = connection.createStatement();
            ResultSet result = statement.executeQuery(sql)) {
            if (!result.next()) {
                throw new AssertionError("Expected a first row for query: " + sql);
            }
            return result.getString(1);
        }
    }

    /**
     * Reads every query row in cursor order, with one string per column.
     *
     * @param connection the caller-owned connection
     * @param sql the query to execute unchanged
     * @return the rows in column order, with {@code null} cells for SQL NULL
     * @throws SQLException if JDBC execution or resource handling fails
     */
    public static List<List<String>> rows(Connection connection, String sql) throws SQLException {
        try (Statement statement = connection.createStatement();
            ResultSet result = statement.executeQuery(sql)) {
            int columns = result.getMetaData().getColumnCount();
            List<List<String>> rows = new ArrayList<>();
            while (result.next()) {
                List<String> row = new ArrayList<>(columns);
                for (int column = 1; column <= columns; column++) {
                    row.add(result.getString(column));
                }
                rows.add(row);
            }
            return rows;
        }
    }
}
