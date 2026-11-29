package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.math.BigDecimal;
import java.sql.CallableStatement;
import java.sql.Connection;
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
class CallBasicGettersTest {
    private static void ddl(Connection connection, String... statements) throws SQLException {
        for (String sql : statements) {
            try (Statement statement = connection.createStatement()) {
                statement.execute(sql);
            }
        }
    }

    @Test
    void eachGetter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection,
                    "CREATE FUNCTION call03_values(OUT a text, OUT b bool, OUT c int2, "
                            + "OUT d int4, OUT e int8, OUT f float4, OUT g float8, "
                            + "OUT h numeric, OUT i bytea) LANGUAGE sql "
                            + "AS $$SELECT 'text'::text, true, 7::int2, 42, "
                            + "9000000000::int8, 1.5::float4, 2.25::float8, "
                            + "3.125::numeric, '\\x0102'::bytea$$");
            try (CallableStatement call = connection.prepareCall(
                    "{call call03_values(?, ?, ?, ?, ?, ?, ?, ?, ?)}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                call.registerOutParameter(2, Types.BOOLEAN);
                call.registerOutParameter(3, Types.SMALLINT);
                call.registerOutParameter(4, Types.INTEGER);
                call.registerOutParameter(5, Types.BIGINT);
                call.registerOutParameter(6, Types.REAL);
                call.registerOutParameter(7, Types.DOUBLE);
                call.registerOutParameter(8, Types.NUMERIC);
                call.registerOutParameter(9, Types.VARBINARY);
                assertFalse(call.execute());
                assertEquals("text", call.getString(1));
                assertFalse(call.wasNull());
                assertTrue(call.getBoolean(2));
                assertFalse(call.wasNull());
                assertEquals((short) 7, call.getShort(3));
                assertFalse(call.wasNull());
                assertEquals((byte) 7, call.getByte(3));
                assertFalse(call.wasNull());
                assertEquals(42, call.getInt(4));
                assertFalse(call.wasNull());
                assertEquals(9000000000L, call.getLong(5));
                assertFalse(call.wasNull());
                assertEquals(1.5f, call.getFloat(6));
                assertFalse(call.wasNull());
                assertEquals(2.25d, call.getDouble(7));
                assertFalse(call.wasNull());
                assertEquals(new BigDecimal("3.125"), call.getBigDecimal(8));
                assertFalse(call.wasNull());
                assertArrayEquals(new byte[] {1, 2}, call.getBytes(9));
                assertFalse(call.wasNull());
            }
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void nullValues(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection,
                    "CREATE FUNCTION call03_nulls(OUT a text, OUT b bool, OUT c int2, "
                            + "OUT d int4, OUT e int8, OUT f float4, OUT g float8, "
                            + "OUT h numeric, OUT i bytea) LANGUAGE sql "
                            + "AS $$SELECT NULL::text, NULL::bool, NULL::int2, "
                            + "NULL::int4, NULL::int8, NULL::float4, NULL::float8, "
                            + "NULL::numeric, NULL::bytea$$");
            try (CallableStatement call = connection.prepareCall(
                    "{call call03_nulls(?, ?, ?, ?, ?, ?, ?, ?, ?)}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                call.registerOutParameter(2, Types.BOOLEAN);
                call.registerOutParameter(3, Types.SMALLINT);
                call.registerOutParameter(4, Types.INTEGER);
                call.registerOutParameter(5, Types.BIGINT);
                call.registerOutParameter(6, Types.REAL);
                call.registerOutParameter(7, Types.DOUBLE);
                call.registerOutParameter(8, Types.NUMERIC);
                call.registerOutParameter(9, Types.VARBINARY);
                assertFalse(call.execute());
                assertNull(call.getString(1));
                assertTrue(call.wasNull());
                assertFalse(call.getBoolean(2));
                assertTrue(call.wasNull());
                assertEquals((short) 0, call.getShort(3));
                assertTrue(call.wasNull());
                assertEquals((byte) 0, call.getByte(3));
                assertTrue(call.wasNull());
                assertEquals(0, call.getInt(4));
                assertTrue(call.wasNull());
                assertEquals(0L, call.getLong(5));
                assertTrue(call.wasNull());
                assertEquals(0f, call.getFloat(6));
                assertTrue(call.wasNull());
                assertEquals(0d, call.getDouble(7));
                assertTrue(call.wasNull());
                assertNull(call.getBigDecimal(8));
                assertTrue(call.wasNull());
                assertNull(call.getBigDecimal(8, 2));
                assertTrue(call.wasNull());
                assertNull(call.getBytes(9));
                assertTrue(call.wasNull());
            }
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void wrongGetter(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection,
                    "CREATE FUNCTION call03_text() RETURNS text "
                            + "LANGUAGE sql AS $$SELECT 'text'::text$$",
                    "CREATE FUNCTION call03_bool() RETURNS bool "
                            + "LANGUAGE sql AS $$SELECT true$$");
            try (CallableStatement call = connection.prepareCall("{? = call call03_text()}")) {
                call.registerOutParameter(1, Types.VARCHAR);
                assertFalse(call.execute());
                assertSqlState("2200G", () -> call.getBoolean(1));
                assertSqlState("2200G", () -> call.getByte(1));
                assertSqlState("2200G", () -> call.getShort(1));
                assertSqlState("2200G", () -> call.getInt(1));
                assertSqlState("2200G", () -> call.getLong(1));
                assertSqlState("2200G", () -> call.getFloat(1));
                assertSqlState("2200G", () -> call.getDouble(1));
                assertSqlState("2200G", () -> call.getBigDecimal(1));
                assertSqlState("2200G", () -> call.getBigDecimal(1, 2));
                assertSqlState("2200G", () -> call.getBytes(1));
            }
            try (CallableStatement call = connection.prepareCall("{? = call call03_bool()}")) {
                call.registerOutParameter(1, Types.BOOLEAN);
                assertFalse(call.execute());
                assertSqlState("2200G", () -> call.getString(1));
            }
        }
    }

    @Test
    void tinyint(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call03_tiny() RETURNS int2 "
                    + "LANGUAGE sql AS $$SELECT 7::int2$$");
            try (CallableStatement call = connection.prepareCall("{? = call call03_tiny()}")) {
                call.registerOutParameter(1, Types.TINYINT);
                assertFalse(call.execute());
                assertEquals((byte) 7, call.getByte(1));
                assertFalse(call.wasNull());
            }
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void scale(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call03_scale() RETURNS numeric "
                    + "LANGUAGE sql AS $$SELECT 1.234::numeric$$");
            try (CallableStatement call = connection.prepareCall("{? = call call03_scale()}")) {
                call.registerOutParameter(1, Types.NUMERIC);
                assertFalse(call.execute());
                assertEquals(new BigDecimal("1.234"), call.getBigDecimal(1, 2));
                assertFalse(call.wasNull());
            }
        }
    }
}