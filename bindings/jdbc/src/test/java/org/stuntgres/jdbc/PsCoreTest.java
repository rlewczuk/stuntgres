package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class PsCoreTest {
    @Test
    void noParameters(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement select = connection.prepareStatement("SELECT 1")) {
            assertTrue(select.execute());
            try (ResultSet rows = select.executeQuery()) {
                assertSingleValue(rows, "1");
            }
            update(connection, "CREATE TEMP TABLE ps_no_parameters (id integer)");
            try (PreparedStatement insert =
                    connection.prepareStatement("INSERT INTO ps_no_parameters VALUES (1)")) {
                assertEquals(1, insert.executeUpdate());
                assertEquals(1L, insert.executeLargeUpdate());
            }
        }
    }

    @Test
    void reExecution(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT 1")) {
            for (int i = 0; i < 3; i++) {
                assertTrue(statement.execute());
                try (ResultSet rows = statement.getResultSet()) {
                    assertSingleValue(rows, "1");
                }
            }
        }
    }

    @Test
    void missingParameter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT ?")) {
            assertPsqlState("22023", statement::execute);
        }
    }

    @Test
    void refusedMethods(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT 1")) {
            String otherSql = "SELECT 2";
            assertAll(
                    () -> assertPsqlState("42809", () -> statement.execute(otherSql)),
                    () -> assertPsqlState("42809", () -> statement.executeQuery(otherSql)),
                    () -> assertPsqlState("42809", () -> statement.executeUpdate(otherSql)),
                    () -> assertPsqlState("42809", () -> statement.addBatch(otherSql)),
                    () -> {
                        if (Mode.current() == Mode.REFERENCE) {
                            stockSqlTextOverloads(statement, otherSql);
                        } else {
                            refusedSqlTextOverloads(statement, otherSql);
                        }
                    });
        }
    }

    private static void stockSqlTextOverloads(PreparedStatement statement, String sql) {
        assertAll(
                () -> assertPsqlState("0100E", () -> statement.executeLargeUpdate(sql)),
                () -> {
                    assertTrue(statement.execute(sql, Statement.RETURN_GENERATED_KEYS));
                    assertOrdinaryResult(statement);
                },
                () -> {
                    assertEquals(-1, statement.executeUpdate(sql, new String[] {"id"}));
                    assertOrdinaryResult(statement);
                });
    }

    private static void assertOrdinaryResult(PreparedStatement statement) throws SQLException {
        try (ResultSet rows = statement.getResultSet()) {
            assertSingleValue(rows, "2");
        }
        try (ResultSet keys = statement.getGeneratedKeys()) {
            assertFalse(keys.next());
        }
    }

    private static void refusedSqlTextOverloads(PreparedStatement statement, String sql) {
        int keys = Statement.RETURN_GENERATED_KEYS;
        int[] indexes = {1};
        String[] columns = {"id"};
        assertAll(
                () -> assertPsqlState("42809", () -> statement.executeLargeUpdate(sql)),
                () -> assertPsqlState("42809", () -> statement.execute(sql, keys)),
                () -> assertPsqlState("42809", () -> statement.execute(sql, indexes)),
                () -> assertPsqlState("42809", () -> statement.execute(sql, columns)),
                () -> assertPsqlState("42809", () -> statement.executeUpdate(sql, keys)),
                () -> assertPsqlState("42809", () -> statement.executeUpdate(sql, indexes)),
                () -> assertPsqlState("42809", () -> statement.executeUpdate(sql, columns)),
                () -> assertPsqlState("42809", () -> statement.executeLargeUpdate(sql, keys)),
                () -> assertPsqlState("42809", () -> statement.executeLargeUpdate(sql, indexes)),
                () -> assertPsqlState("42809", () -> statement.executeLargeUpdate(sql, columns)));
    }

    @Test
    void executeQueryOnAnInsert(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            update(connection, "CREATE TEMP TABLE ps_query_insert (id integer)");
            try (PreparedStatement statement =
                    connection.prepareStatement("INSERT INTO ps_query_insert VALUES (1)")) {
                assertPsqlState("02000", statement::executeQuery);
            }
            assertEquals("1", org.stuntgres.testing.JdbcAsserts.queryString(
                    connection, "SELECT id FROM ps_query_insert"));
        }
    }

    @Test
    void executeUpdateOnASelect(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT 1")) {
            assertPsqlState("0100E", statement::executeUpdate);
        }
    }

    @Test
    void poolable(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT 1")) {
            assertTrue(statement.isPoolable());
            statement.setPoolable(false);
            assertFalse(statement.isPoolable());
            statement.setPoolable(true);
            assertTrue(statement.isPoolable());
        }
    }

    @Test
    void parseErrorsAtPrepare(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                PreparedStatement statement = connection.prepareStatement("SELECT {fn abs(1");
                ResultSet rows = statement.executeQuery()) {
            assertSingleValue(rows, "1");
        }
    }

    @Test
    void closedStatement(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            PreparedStatement statement = connection.prepareStatement("SELECT 1");
            statement.close();
            assertAll(
                    () -> assertPsqlState("55000", statement::execute),
                    () -> {
                        if (Mode.current() == Mode.REFERENCE) {
                            assertDoesNotThrow(statement::clearParameters);
                            assertTrue(statement.isClosed());
                            assertFalse(connection.isClosed());
                        } else {
                            assertPsqlState("55000", statement::clearParameters);
                        }
                    });
        }
    }

    static void assertSingleValue(ResultSet rows, String expected) throws SQLException {
        assertTrue(rows.next());
        assertEquals(expected, rows.getString(1));
        assertFalse(rows.next());
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}
