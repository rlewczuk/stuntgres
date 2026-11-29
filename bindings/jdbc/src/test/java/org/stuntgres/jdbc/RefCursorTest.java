package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class RefCursorTest {
    private static void ddl(Connection connection, String... statements) throws SQLException {
        for (String sql : statements) {
            try (Statement statement = connection.createStatement()) {
                statement.execute(sql);
            }
        }
    }

    private static void assertRows(ResultSet rows) throws SQLException {
        assertTrue(rows.next());
        assertEquals(10, rows.getInt(1));
        assertEquals("ten", rows.getString(2));
        assertTrue(rows.next());
        assertEquals(20, rows.getInt(1));
        assertEquals("twenty", rows.getString(2));
        assertFalse(rows.next());
    }

    @Test
    void getObjectOnColumn(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call05_outer() RETURNS refcursor LANGUAGE plpgsql "
                    + "AS $$ DECLARE c refcursor := 'rc05_outer'; BEGIN "
                    + "OPEN c FOR SELECT 10 AS id, 'ten'::text AS label "
                    + "UNION ALL SELECT 20, 'twenty'; RETURN c; END $$");
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement();
                    ResultSet rs = statement.executeQuery("SELECT call05_outer() AS c")) {
                assertTrue(rs.next());
                ResultSet fetched = assertInstanceOf(ResultSet.class, rs.getObject(1));
                assertEquals("rc05_outer", rs.getString(1));
                try (ResultSet rows = fetched) {
                    assertRows(rows);
                }
            }
        }
    }

    @Test
    void callableOther(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call05_other() RETURNS refcursor LANGUAGE plpgsql "
                    + "AS $$ DECLARE c refcursor := 'rc05_other'; BEGIN "
                    + "OPEN c FOR SELECT 10 AS id, 'ten'::text AS label "
                    + "UNION ALL SELECT 20, 'twenty'; RETURN c; END $$");
            connection.setAutoCommit(false);
            try (CallableStatement call = connection.prepareCall("{? = call call05_other()}")) {
                call.registerOutParameter(1, Types.OTHER);
                assertFalse(call.execute());
                try (ResultSet rows = assertInstanceOf(ResultSet.class, call.getObject(1))) {
                    assertRows(rows);
                }
            }
        }
    }

    @Test
    void callableRefCursor(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call05_ref() RETURNS refcursor LANGUAGE plpgsql "
                    + "AS $$ DECLARE c refcursor := 'rc05_ref'; BEGIN "
                    + "OPEN c FOR SELECT 10 AS id, 'ten'::text AS label "
                    + "UNION ALL SELECT 20, 'twenty'; RETURN c; END $$");
            connection.setAutoCommit(false);
            try (CallableStatement call = connection.prepareCall("{? = call call05_ref()}")) {
                call.registerOutParameter(1, Types.REF_CURSOR);
                assertFalse(call.execute());
                try (ResultSet rows = assertInstanceOf(ResultSet.class, call.getObject(1))) {
                    assertRows(rows);
                }
            }
        }
    }

    @Test
    void classForm(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call05_class() RETURNS refcursor LANGUAGE plpgsql "
                    + "AS $$ DECLARE c refcursor := 'rc05_class'; BEGIN "
                    + "OPEN c FOR SELECT 10 AS id, 'ten'::text AS label "
                    + "UNION ALL SELECT 20, 'twenty'; RETURN c; END $$");
            connection.setAutoCommit(false);
            try (CallableStatement call = connection.prepareCall("{? = call call05_class()}")) {
                call.registerOutParameter(1, Types.REF_CURSOR);
                assertFalse(call.execute());
                try (ResultSet rows =
                        assertInstanceOf(ResultSet.class, call.getObject(1, ResultSet.class))) {
                    assertRows(rows);
                }
            }
        }
    }

    @Test
    void cursorClosed(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call05_closed() RETURNS refcursor LANGUAGE plpgsql "
                    + "AS $$ DECLARE c refcursor := 'rc05_closed'; BEGIN "
                    + "OPEN c FOR SELECT 10 AS id, 'ten'::text AS label "
                    + "UNION ALL SELECT 20, 'twenty'; RETURN c; END $$");
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement();
                    ResultSet rs = statement.executeQuery("SELECT call05_closed()")) {
                assertTrue(rs.next());
                try (ResultSet rows = assertInstanceOf(ResultSet.class, rs.getObject(1))) {
                    assertRows(rows);
                }
            }
            assertSqlState("34000", () -> {
                try (Statement statement = connection.createStatement()) {
                    statement.execute("FETCH ALL FROM \"rc05_closed\"");
                }
            });
        }
    }

    @Test
    void autocommit(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call05_auto() RETURNS refcursor LANGUAGE plpgsql "
                    + "AS $$ DECLARE c refcursor := 'rc05_auto'; BEGIN "
                    + "OPEN c FOR SELECT 10 AS id, 'ten'::text AS label "
                    + "UNION ALL SELECT 20, 'twenty'; RETURN c; END $$");
            try (CallableStatement call = connection.prepareCall("{? = call call05_auto()}")) {
                call.registerOutParameter(1, Types.REF_CURSOR);
                assertSqlState("34000", call::execute);
            }
        }
    }

    @Test
    void uuidOnUnopenedCursor(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement();
                ResultSet rows = statement.executeQuery("SELECT 'c1'::refcursor")) {
            assertTrue(rows.next());
            assertSqlState("34000", () -> rows.getObject(1, UUID.class));
        }
    }

    @Test
    void uuidOnNullCursor(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                Statement statement = connection.createStatement();
                ResultSet rows = statement.executeQuery("SELECT NULL::refcursor")) {
            assertTrue(rows.next());
            assertNull(rows.getObject(1, UUID.class));
            assertTrue(rows.wasNull());
        }
    }
}