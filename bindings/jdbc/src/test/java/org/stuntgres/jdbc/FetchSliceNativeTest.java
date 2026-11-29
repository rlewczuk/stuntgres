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
}