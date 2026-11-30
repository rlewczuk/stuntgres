package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.Feature;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.NativeOnly;
import org.stuntgres.testing.RequiresFeature;
import org.stuntgres.testing.TestDatabase;

/**
 * Proves with a libspq portal that a query behind a fetch size is executed one slice at
 * a time: an error in the fourth row cannot appear before the second fetch.
 */
@DatabaseTest
@NativeOnly
@RequiresFeature(Feature.EXT_BIND_PORTAL)
class FetchSliceNativeTest {
    private static final String FIVE_ROWS = "SELECT g FROM generate_series(1, 5) g";
    private static final String DIVISION = "SELECT 1 / (4 - g) FROM generate_series(1, 5) g";

    @Test
    void sliceProof(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            assertFalse(connection.isClosed());
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement()) {
                statement.setFetchSize(2);
                try (ResultSet rows = statement.executeQuery(DIVISION)) {
                    assertTrue(rows.next());
                    assertEquals(0, rows.getInt(1));
                    assertTrue(rows.next());
                    assertEquals(0, rows.getInt(1));
                    // Row four divides by zero; only the second fetch reaches it.
                    assertSqlState("22012", rows::next);
                }
            }
            connection.rollback();
            try (Statement statement = connection.createStatement();
                    ResultSet rows = statement.executeQuery("SELECT 1")) {
                assertTrue(rows.next());
                assertEquals(1, rows.getInt(1));
            }
            assertFalse(connection.isClosed());
        }
    }

    @Test
    void closeAllResultsReleasesPortal(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement();
                    Statement probe = connection.createStatement()) {
                statement.setFetchSize(2);
                // execute() leaves the outcome unhanded (resultSet == null); executeQuery
                // would hand it out and the existing close path would hide the defect.
                assertTrue(statement.execute(FIVE_ROWS));
                // The first Execute fetched two rows and suspended, so exactly one
                // stuntgres_s<n> statement is open.
                assertEquals(1, preparedStatementCount(probe));
                assertFalse(statement.getMoreResults(Statement.CLOSE_ALL_RESULTS));
                assertEquals(0, preparedStatementCount(probe));
                assertTrue(statement.execute(FIVE_ROWS));
                assertEquals(1, preparedStatementCount(probe));
                // The no-arg form delegates to CLOSE_ALL_RESULTS (StmtResults.java:47-49).
                assertFalse(statement.getMoreResults());
                assertEquals(0, preparedStatementCount(probe));
            }
            connection.rollback();
            assertFalse(connection.isClosed());
        }
    }

    private static int preparedStatementCount(Statement probe) throws SQLException {
        try (ResultSet rows = probe.executeQuery(
                "SELECT count(*) FROM pg_catalog.pg_prepared_statements"
                        + " WHERE name LIKE 'stuntgres_s%'")) {
            assertTrue(rows.next());
            return rows.getInt(1);
        }
    }
}