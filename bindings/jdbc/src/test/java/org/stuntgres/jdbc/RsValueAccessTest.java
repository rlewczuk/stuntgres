package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.SQLException;
import java.sql.Statement;
import java.util.Properties;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.ConversionContext;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class RsValueAccessTest {
    @Test
    void textAndNull(TestDatabase db) throws SQLException {
        withRows(db, "SELECT 'x'::text AS value, NULL::int4 AS missing", rows -> {
            assertTrue(rows.next());
            assertEquals("x", rows.text(1));
            assertFalse(rows.wasNull());
            assertNull(rows.text(2));
            assertTrue(rows.wasNull());
            assertEquals(1, rows.findColumn("value"));
            assertTrue(rows.wasNull());
            assertEquals("x", rows.text(1));
            assertFalse(rows.wasNull());
        });
    }

    @Test
    void noCurrentRow(TestDatabase db) throws SQLException {
        withRows(db, "SELECT NULL::int4", rows -> {
            assertSqlState(PSQLException.class, "24000", () -> rows.text(1));
            assertSqlState(PSQLException.class, "24000", () -> rows.text(0));
            assertSqlState(PSQLException.class, "24000", () -> rows.raw(2));
            assertFalse(rows.wasNull());
            assertTrue(rows.next());
            assertNull(rows.text(1));
            assertTrue(rows.wasNull());
            assertFalse(rows.next());
            assertSqlState(PSQLException.class, "24000", () -> rows.text(1));
            assertSqlState(PSQLException.class, "24000", () -> rows.raw(1));
            assertTrue(rows.wasNull());
        });
    }

    @Test
    void badIndex(TestDatabase db) throws SQLException {
        withRows(db, "SELECT 'x'::text, NULL::int4", rows -> {
            assertTrue(rows.next());
            assertNull(rows.text(2));
            assertSqlState(PSQLException.class, "22023", () -> rows.text(0));
            assertSqlState(PSQLException.class, "22023", () -> rows.text(3));
            assertSqlState(PSQLException.class, "22023", () -> rows.raw(0));
            assertSqlState(PSQLException.class, "22023", () -> rows.raw(3));
            assertTrue(rows.wasNull());
            assertEquals("x", rows.text(1));
            assertFalse(rows.wasNull());
        });
    }

    @Test
    void typeFacts(TestDatabase db) throws SQLException {
        withRows(db, "SELECT 12.34::numeric(10,2), 'text'::varchar(5)", rows -> {
            assertTrue(rows.next());
            assertEquals("12.34", rows.text(1));
            assertEquals(1700, rows.oid(1));
            assertEquals(655366, rows.typmod(1));
            assertEquals("numeric", rows.pgType(1).name());
            assertEquals("text", rows.text(2));
            assertEquals(1043, rows.oid(2));
            assertEquals(9, rows.typmod(2));
            assertEquals("varchar", rows.pgType(2).name());
        });
    }

    @Test
    void rawBytes(TestDatabase db) throws SQLException {
        withRows(db, "SELECT 'ż'::text, NULL::text, ''::text", rows -> {
            assertTrue(rows.next());
            assertArrayEquals(new byte[] {(byte) 0xc5, (byte) 0xbc}, rows.raw(1));
            assertFalse(rows.wasNull());
            assertNull(rows.raw(2));
            assertTrue(rows.wasNull());
            assertArrayEquals(new byte[0], rows.raw(3));
            assertFalse(rows.wasNull());
        });
    }

    @Test
    void closedBeforePositionAndIndex(TestDatabase db) throws SQLException {
        withRows(db, "SELECT 1", rows -> {
            rows.close();
            assertSqlState(PSQLException.class, "55000", () -> rows.text(0));
            assertSqlState(PSQLException.class, "55000", () -> rows.raw(2));
        });
    }

    @Test
    void contextUsesTheConnection(TestDatabase db) throws SQLException {
        Properties properties = new Properties();
        properties.setProperty("stringtype", "unspecified");
        properties.setProperty("convertBooleanToNumeric", "true");
        try (PgConnection conn = (PgConnection) db.connect(properties);
                Statement stmt = conn.createStatement();
                RsColumns rows = (RsColumns) stmt.executeQuery("SELECT TRUE")) {
            conn.lock.lock();
            try {
                ConversionContext context = rows.context();
                assertSame(conn.typeLookup(), context.types());
                assertTrue(context.stringTypeUnspecified());
                assertTrue(context.convertBooleanToNumeric());
            } finally {
                conn.lock.unlock();
            }
        }
    }

    private static void withRows(TestDatabase db, String sql, ColumnReads reads)
            throws SQLException {
        try (PgConnection conn = (PgConnection) db.connect(); Statement stmt = conn.createStatement();
                RsColumns rows = (RsColumns) stmt.executeQuery(sql)) {
            conn.lock.lock();
            try {
                reads.run(rows);
            } finally {
                conn.lock.unlock();
            }
        }
    }

    @FunctionalInterface
    private interface ColumnReads {
        void run(RsColumns rows) throws SQLException;
    }
}
