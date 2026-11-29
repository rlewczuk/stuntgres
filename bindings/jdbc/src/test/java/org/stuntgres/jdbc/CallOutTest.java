package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.math.BigDecimal;
import java.sql.CallableStatement;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class CallOutTest {
    private static void ddl(Connection connection, String... statements) throws SQLException {
        for (String sql : statements) {
            try (Statement statement = connection.createStatement()) {
                statement.execute(sql);
            }
        }
    }

    @Test
    void functionReturn(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE OR REPLACE FUNCTION call02a_upper(text) RETURNS text "
                    + "LANGUAGE sql AS 'select upper($1)'");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call02a_upper(?)}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                call.setString(2, "a");
                assertFalse(call.execute());
                assertEquals("A", call.getObject(1));
                assertFalse(call.wasNull());
            }
        }
    }

    // The engine admits only string_to_table as a FROM source
    // (internal/engine/functions/string_source.go:11-13 and
    // internal/engine/analyze/query_from_bind.go:1087-1088), so the built-in upper
    // cannot back the select form of a call in server mode.
    @Test
    @Modes({Mode.REFERENCE, Mode.ORACLE})
    void builtinUpperSource(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("{? = call upper(?)}")) {
            call.registerOutParameter(1, Types.VARCHAR);
            call.setString(2, "a");
            assertFalse(call.execute());
            assertEquals("A", call.getObject(1));
            assertFalse(call.wasNull());
            call.setString(2, "b");
            assertFalse(call.execute());
            assertEquals("B", call.getObject(1));
        }
    }

    @Test
    void outAndInout(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call02a_io(IN a integer, INOUT b integer, "
                    + "OUT c text) RETURNS record LANGUAGE plpgsql "
                    + "AS $$ BEGIN b := b + a; c := 'total'; END $$");
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_io(?, ?, ?)}")) {
                call.registerOutParameter(2, Types.INTEGER);
                call.registerOutParameter(3, Types.VARCHAR);
                call.setInt(1, 2);
                call.setInt(2, 40);
                assertEquals(0, call.executeUpdate());
                assertEquals(42, call.getObject(2));
                assertEquals("total", call.getObject(3));
                assertFalse(call.wasNull());
            }
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_io(?, ?, ?)}")) {
                call.registerOutParameter(2, Types.INTEGER);
                call.registerOutParameter(3, Types.VARCHAR);
                call.setInt(1, 2);
                call.setInt(2, 40);
                assertSqlState("02000", call::executeQuery);
            }
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_io(?, ?, ?)}")) {
                call.registerOutParameter(2, Types.INTEGER);
                call.registerOutParameter(3, Types.VARCHAR);
                call.setInt(1, 2);
                call.setInt(2, 40);
                assertSqlState("02000", call::executeLargeUpdate);
            }
        }
    }

    @Test
    void normalization(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection,
                    "CREATE FUNCTION call02a_i2() RETURNS int2 "
                            + "LANGUAGE sql AS 'SELECT 7::int2'",
                    "CREATE FUNCTION call02a_text_norm() RETURNS text "
                            + "LANGUAGE sql AS 'SELECT ''x''::text'",
                    "CREATE FUNCTION call02a_num() RETURNS numeric "
                            + "LANGUAGE sql AS 'SELECT 1.25::numeric'",
                    "CREATE FUNCTION call02a_f8_norm() RETURNS float8 "
                            + "LANGUAGE sql AS 'SELECT 1.5::float8'",
                    "CREATE FUNCTION call02a_bytea() RETURNS bytea "
                            + "LANGUAGE sql AS 'SELECT ''\\x0102''::bytea'",
                    "CREATE FUNCTION call02a_bool() RETURNS bool "
                            + "LANGUAGE sql AS 'SELECT true'");
            try (CallableStatement call = connection.prepareCall("{? = call call02a_i2()}")) {
                call.registerOutParameter(1, Types.TINYINT);
                call.execute();
                Object value = call.getObject(1);
                assertInstanceOf(Integer.class, value);
                assertEquals(7, value);
            }
            try (CallableStatement call =
                    connection.prepareCall("{? = call call02a_text_norm()}")) {
                call.registerOutParameter(1, Types.LONGVARCHAR);
                call.execute();
                Object value = call.getObject(1);
                assertInstanceOf(String.class, value);
                assertEquals("x", value);
            }
            try (CallableStatement call = connection.prepareCall("{? = call call02a_num()}")) {
                call.registerOutParameter(1, Types.DECIMAL);
                call.execute();
                Object value = call.getObject(1);
                assertInstanceOf(BigDecimal.class, value);
                assertEquals(new BigDecimal("1.25"), value);
            }
            try (CallableStatement call =
                    connection.prepareCall("{? = call call02a_f8_norm()}")) {
                call.registerOutParameter(1, Types.FLOAT);
                call.execute();
                Object value = call.getObject(1);
                assertInstanceOf(Double.class, value);
                assertEquals(1.5, value);
            }
            try (CallableStatement call = connection.prepareCall("{? = call call02a_bytea()}")) {
                call.registerOutParameter(1, Types.VARBINARY);
                call.execute();
                Object value = call.getObject(1);
                assertInstanceOf(byte[].class, value);
                assertArrayEquals(new byte[] {1, 2}, (byte[]) value);
            }
            try (CallableStatement call = connection.prepareCall("{? = call call02a_bool()}")) {
                call.registerOutParameter(1, Types.BOOLEAN);
                call.execute();
                Object value = call.getObject(1);
                assertInstanceOf(Boolean.class, value);
                assertEquals(Boolean.TRUE, value);
            }
        }
    }

    @Test
    void realFromDouble(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call02a_f8_real() RETURNS float8 "
                    + "LANGUAGE sql AS 'SELECT 1.5::float8'");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call02a_f8_real()}")) {
                call.registerOutParameter(1, Types.REAL);
                assertFalse(call.execute());
                Object value = call.getObject(1);
                assertInstanceOf(Float.class, value);
                assertEquals(1.5f, value);
                assertFalse(call.wasNull());
            }
        }
    }

    @Test
    void typeMismatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call02a_text_mismatch() RETURNS text "
                    + "LANGUAGE sql AS 'SELECT ''x''::text'");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call02a_text_mismatch()}")) {
                call.registerOutParameter(1, Types.INTEGER);
                assertSqlState("42821", call::execute);
            }
        }
    }

    @Test
    void columnCountMismatch(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection,
                    "CREATE FUNCTION call02a_io_mismatch(IN a integer, INOUT b integer, "
                            + "OUT c text) RETURNS record LANGUAGE plpgsql "
                            + "AS $$ BEGIN b := b + a; c := 'total'; END $$",
                    "CREATE FUNCTION call02a_one_out(OUT a integer) "
                            + "LANGUAGE sql AS 'SELECT 1'");
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_io_mismatch(?, ?, ?)}")) {
                call.setInt(1, 2);
                call.setInt(2, 40);
                call.registerOutParameter(3, Types.VARCHAR);
                assertSqlState("42601", call::execute);
            }
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_one_out(?, ?)}")) {
                call.registerOutParameter(1, Types.INTEGER);
                call.registerOutParameter(2, Types.INTEGER);
                assertSqlState("42601", call::execute);
            }
        }
    }

    @Test
    void noRow(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call02a_none() RETURNS SETOF integer "
                    + "LANGUAGE sql AS 'SELECT 1 WHERE false'");
            try (CallableStatement call = connection.prepareCall("{? = call call02a_none()}")) {
                call.registerOutParameter(1, Types.INTEGER);
                assertSqlState("02000", call::execute);
            }
        }
    }

    @Test
    void getterBeforeExecute(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("{? = call upper(?)}")) {
            call.registerOutParameter(1, Types.VARCHAR);
            call.setString(2, "a");
            assertSqlState("02000", () -> call.getObject(1));
        }
    }

    @Test
    void noOutRegistered(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call02a_text_none() RETURNS text "
                    + "LANGUAGE sql AS 'SELECT ''x''::text'");
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_text_none()}")) {
                assertTrue(call.execute());
                assertSqlState("55000", () -> call.getObject(1));
            }
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_text_none()}")) {
                assertSqlState("55000", () -> call.getObject(1));
            }
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_text_none()}")) {
                assertEquals(0, call.executeUpdate());
            }
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_text_none()}")) {
                try (ResultSet rows = call.executeQuery()) {
                    assertTrue(rows.next());
                    assertEquals("x", rows.getString(1));
                    assertFalse(rows.next());
                }
            }
            try (CallableStatement call =
                    connection.prepareCall("{call call02a_text_none()}")) {
                assertSqlState("0100E", call::executeLargeUpdate);
            }
        }
    }

    @Test
    void wasNull(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection,
                    "CREATE FUNCTION call02a_value() RETURNS text "
                            + "LANGUAGE sql AS 'SELECT ''x''::text'",
                    "CREATE FUNCTION call02a_null() RETURNS text "
                            + "LANGUAGE sql AS 'SELECT null::text'");
            try (CallableStatement call = connection.prepareCall("{? = call call02a_value()}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                assertSqlState("55000", call::wasNull);
                assertFalse(call.execute());
                assertSqlState("55000", call::wasNull);
                assertEquals("x", call.getObject(1));
                assertFalse(call.wasNull());
            }
            try (CallableStatement call = connection.prepareCall("{? = call call02a_null()}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                assertFalse(call.execute());
                assertNull(call.getObject(1));
                assertTrue(call.wasNull());
            }
        }
    }

    @Test
    void notAFunction(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("select upper(?)")) {
            assertSqlState("2F003", () -> call.registerOutParameter(1, Types.VARCHAR));
        }
    }

    @Test
    void reExecution(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE OR REPLACE FUNCTION call02a_upper(text) RETURNS text "
                    + "LANGUAGE sql AS 'select upper($1)'");
            try (CallableStatement call =
                    connection.prepareCall("{? = call call02a_upper(?)}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                call.setString(2, "a");
                assertFalse(call.execute());
                assertEquals("A", call.getObject(1));
                call.setString(2, "b");
                assertFalse(call.execute());
                assertEquals("B", call.getObject(1));
                call.clearParameters();
                assertEquals("B", call.getObject(1));
                call.setString(2, "c");
                assertSqlState("22023", call::execute);
            }
        }
    }

    @Test
    void indexOutOfRange(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("{? = call upper(?)}")) {
            assertSqlState("22023", () -> call.registerOutParameter(0, Types.VARCHAR));
            assertSqlState("22023", () -> call.registerOutParameter(3, Types.VARCHAR));
        }
    }
}