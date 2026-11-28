package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.jdbc.PsCoreTest.assertSingleValue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.ResultSet;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.Oid;
import org.stuntgres.core.ParamValue;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PsCoreBindTest {
    @Test
    void bindAndExecute(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                PgPreparedStatement statement = prepare(connection, "SELECT ? + 1")) {
            statement.bind(1, new ParamValue(Oid.INT4, "41"));
            for (int i = 0; i < 2; i++) {
                try (ResultSet rows = statement.executeQuery()) {
                    assertSingleValue(rows, "42");
                }
            }
            statement.bind(1, new ParamValue(Oid.INT4, "42"));
            try (ResultSet rows = statement.executeQuery()) {
                assertSingleValue(rows, "43");
            }
        }
    }

    @Test
    void bindIndex(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                PgPreparedStatement statement = prepare(connection, "SELECT ?")) {
            ParamValue value = new ParamValue(Oid.INT4, "1");
            assertAll(
                    () -> assertSqlState(PSQLException.class, "22023",
                            () -> statement.bind(0, value)),
                    () -> assertSqlState(PSQLException.class, "22023",
                            () -> statement.bind(2, value)));
        }
    }

    @Test
    void clearParameters(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                PgPreparedStatement statement = prepare(connection, "SELECT ?")) {
            statement.bind(1, new ParamValue(Oid.INT4, "1"));
            try (ResultSet rows = statement.executeQuery()) {
                assertSingleValue(rows, "1");
            }
            statement.clearParameters();
            assertSqlState(PSQLException.class, "22023", statement::execute);
        }
    }

    @Test
    void parametersOverStatements(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                PgPreparedStatement statement =
                        prepare(connection, "SELECT ?; SELECT 2; SELECT ?, ?")) {
            statement.bind(1, new ParamValue(Oid.INT4, "11"));
            statement.bind(2, new ParamValue(Oid.INT4, "22"));
            statement.bind(3, new ParamValue(Oid.INT4, "33"));
            assertTrue(statement.execute());
            try (ResultSet rows = statement.getResultSet()) {
                assertSingleValue(rows, "11");
            }
            assertTrue(statement.getMoreResults());
            try (ResultSet rows = statement.getResultSet()) {
                assertSingleValue(rows, "2");
            }
            assertTrue(statement.getMoreResults());
            try (ResultSet rows = statement.getResultSet()) {
                assertTrue(rows.next());
                assertEquals("22", rows.getString(1));
                assertEquals("33", rows.getString(2));
                assertFalse(rows.next());
            }
            assertFalse(statement.getMoreResults());
            assertEquals(-1, statement.getUpdateCount());
        }
    }

    @Test
    void nullParameter(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect();
                PgPreparedStatement statement = prepare(connection, "SELECT ?")) {
            statement.bind(1, new ParamValue(Oid.INT4, null));
            try (ResultSet rows = statement.executeQuery()) {
                assertTrue(rows.next());
                assertNull(rows.getString(1));
                assertTrue(rows.wasNull());
                assertFalse(rows.next());
            }
        }
    }

    @Test
    void toStringIsTheText(TestDatabase db) throws SQLException {
        String sql = " SELECT {fn abs(?)}; ";
        try (PgConnection connection = (PgConnection) db.connect();
                PgPreparedStatement statement = prepare(connection, sql)) {
            statement.bind(1, new ParamValue(Oid.INT4, "1"));
            assertEquals(sql, statement.toString());
        }
    }

    private static PgPreparedStatement prepare(PgConnection connection, String sql)
            throws SQLException {
        return (PgPreparedStatement) connection.prepareStatement(sql);
    }
}
