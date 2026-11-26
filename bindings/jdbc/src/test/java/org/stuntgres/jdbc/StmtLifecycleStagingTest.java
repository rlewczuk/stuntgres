package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class StmtLifecycleStagingTest {
    @Test
    @Modes(Mode.REFERENCE)
    void referencePreparedStatements(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement first = connection.prepareStatement("SELECT 1");
                Statement second = connection.prepareStatement("SELECT 1")) {
            assertLifecycle(first, second);
        }
    }

    @Test
    @Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
    void bindingPreparedStatements(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PgConnection owner = (PgConnection) connection;
            int holdability = connection.getHoldability();
            try (Statement first = new PgPreparedStatement(owner, "SELECT 1",
                        ResultSet.TYPE_FORWARD_ONLY, ResultSet.CONCUR_READ_ONLY,
                        holdability, null);
                    Statement second = new PgPreparedStatement(owner, "SELECT 1",
                        ResultSet.TYPE_FORWARD_ONLY, ResultSet.CONCUR_READ_ONLY,
                        holdability, null)) {
                assertLifecycle(first, second);
            }
        }
    }

    private static void assertLifecycle(Statement first, Statement second) throws SQLException {
        assertFalse(first.isClosed());
        assertFalse(second.isClosed());

        first.close();
        assertTrue(first.isClosed());
        assertFalse(second.isClosed());

        first.close();
        assertTrue(first.isClosed());
        assertFalse(second.isClosed());
    }
}
