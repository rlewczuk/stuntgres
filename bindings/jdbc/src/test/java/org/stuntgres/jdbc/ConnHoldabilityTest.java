package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class ConnHoldabilityTest {
    @Test
    void holdabilityIsConnectionLocal(TestDatabase db) throws SQLException {
        try (Connection first = db.connect(); Connection second = db.connect()) {
            assertEquals(ResultSet.CLOSE_CURSORS_AT_COMMIT, first.getHoldability());
            assertEquals(ResultSet.CLOSE_CURSORS_AT_COMMIT, second.getHoldability());

            first.setHoldability(ResultSet.HOLD_CURSORS_OVER_COMMIT);
            assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT, first.getHoldability());
            assertEquals(ResultSet.CLOSE_CURSORS_AT_COMMIT, second.getHoldability());

            assertSqlState("22023", () -> first.setHoldability(9999));
            assertEquals(ResultSet.HOLD_CURSORS_OVER_COMMIT, first.getHoldability());

            first.setHoldability(ResultSet.CLOSE_CURSORS_AT_COMMIT);
            assertEquals(ResultSet.CLOSE_CURSORS_AT_COMMIT, first.getHoldability());
        }
    }

    @Test
    void closedConnectionRejectsHoldability(TestDatabase db) throws SQLException {
        try (Connection resource = db.connect()) {
            Connection connection = resource;
            connection.close();

            assertSqlState("08003", connection::getHoldability);
            assertSqlState("08003",
                    () -> connection.setHoldability(ResultSet.HOLD_CURSORS_OVER_COMMIT));
            assertSqlState("08003", () -> connection.setHoldability(9999));
        }
    }
}
