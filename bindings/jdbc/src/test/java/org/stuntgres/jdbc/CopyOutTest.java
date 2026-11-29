package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.copy.CopyOut;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class CopyOutTest {
    private static final byte[] ROW_ONE = "1\tone\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] ROW_TWO = "2\ttwo\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] ROW_THREE = "3\tthree\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] ROW_FOUR = "4\tfour\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] NULL_ROW = "1\t\\N\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] TEXT_ROW = "2\tx\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] CANCEL_ONE = "1\tx\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] CANCEL_TWO = "2\tx\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] TEN_ROW = "10\tten\n".getBytes(StandardCharsets.UTF_8);
    private static final byte[] ONE_ROW = "1\n".getBytes(StandardCharsets.UTF_8);

    @Test
    void copyOut(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_out (a int, b text)");
            update(connection, "INSERT INTO copy_out VALUES (1, 'one'), (2, 'two'), "
                    + "(3, 'three'), (4, 'four')");
            String copy = "COPY (SELECT a, b FROM copy_out ORDER BY a) TO STDOUT";
            CopyOut out = (CopyOut) connection.startCopy(copy);

            // pgjdbc 42.7.13 CopyManager.copyOut (P:1).
            assertEquals(2, out.getFieldCount());
            assertEquals(0, out.getFormat());
            assertEquals(0, out.getFieldFormat(0));
            assertTrue(out.isActive());
            assertEquals(-1L, out.getHandledRowCount());

            // pgjdbc 42.7.13 CopyOut.readFromCopy, text rows 1-4 (P:2-5).
            assertArrayEquals(ROW_ONE, out.readFromCopy());
            assertArrayEquals(ROW_TWO, out.readFromCopy());
            assertArrayEquals(ROW_THREE, out.readFromCopy());
            assertArrayEquals(ROW_FOUR, out.readFromCopy());

            // pgjdbc 42.7.13 CopyOut.readFromCopy, end of copy (P:6).
            assertNull(out.readFromCopy());

            // pgjdbc 42.7.13 CopyOut.readFromCopy, state after the end (P:7).
            assertFalse(out.isActive());
            assertEquals(4L, out.getHandledRowCount());
        }
    }

    @Test
    void nullValue(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_out_null (a int, b text)");
            update(connection, "INSERT INTO copy_out_null VALUES (1, NULL), (2, 'x')");
            String copy = "COPY (SELECT a, b FROM copy_out_null ORDER BY a) TO STDOUT";
            CopyOut out = (CopyOut) connection.startCopy(copy);

            // pgjdbc 42.7.13 CopyOut.readFromCopy, a NULL in text format (P:11).
            assertArrayEquals(NULL_ROW, out.readFromCopy());
            // pgjdbc 42.7.13 CopyOut.readFromCopy, the following text row (P:12).
            assertArrayEquals(TEXT_ROW, out.readFromCopy());
            // pgjdbc 42.7.13 CopyOut.readFromCopy, end of copy (P:13).
            assertNull(out.readFromCopy());
            // pgjdbc 42.7.13 CopyOut.readFromCopy, state after the end (P:14).
            assertFalse(out.isActive());
            assertEquals(2L, out.getHandledRowCount());
        }
    }

    @Test
    void nonBlocking(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            String copy = "COPY (SELECT 10, 'ten') TO STDOUT";
            CopyOut out = (CopyOut) connection.startCopy(copy);

            // pgjdbc 42.7.13 CopyOut.readFromCopy(false) returns the next row (P:15).
            assertArrayEquals(TEN_ROW, out.readFromCopy(false));
            assertTrue(out.isActive());
            // pgjdbc 42.7.13 CopyOut.readFromCopy(false) at the end (P:16).
            assertNull(out.readFromCopy());
        }
    }

    @Test
    void cancelMidway(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_out_cancel (a int, b text)");
            update(connection, "INSERT INTO copy_out_cancel "
                    + "SELECT g, 'x' FROM generate_series(1, 100000) g");
            String copy = "COPY (SELECT a, b FROM copy_out_cancel ORDER BY a) TO STDOUT";
            CopyOut out = (CopyOut) connection.startCopy(copy);

            // pgjdbc 42.7.13 CopyOut.readFromCopy, the first two rows (P:17-18).
            assertArrayEquals(CANCEL_ONE, out.readFromCopy());
            assertArrayEquals(CANCEL_TWO, out.readFromCopy());

            // pgjdbc 42.7.13 CopyOut.cancelCopy returns normally (P:19).
            out.cancelCopy();
            // pgjdbc 42.7.13 CopyOut.cancelCopy, state after the cancel (P:20).
            assertFalse(out.isActive());
            assertEquals(-1L, out.getHandledRowCount());

            // pgjdbc 42.7.13 CopyOut.readFromCopy after cancel (P:21).
            assertSqlState(PSQLException.class, "55000", out::readFromCopy);
            // pgjdbc 42.7.13 CopyOut.cancelCopy on the inactive operation (design 7.2).
            assertSqlState(PSQLException.class, "55000", out::cancelCopy);
            // This driver drains the abort inside cancelCopy, so the next statement
            // returns 7 at once (P:23; the pgjdbc probe shows 57014 first at P:22).
            assertEquals("7", queryString(connection, "SELECT 7"));
        }
    }

    @Test
    void statementDuringCopy(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            String copy = "COPY (SELECT g FROM generate_series(1, 2) g) TO STDOUT";
            CopyOut out = (CopyOut) connection.startCopy(copy);

            // The copy has two rows; the first one is "1\n" (plan 4.5).
            assertArrayEquals(ONE_ROW, out.readFromCopy());

            // A statement while the copy is active is refused client-side with 55000
            // (design 7.1; pgjdbc blocks here instead, PF).
            assertSqlState(PSQLException.class, "55000", () -> {
                try (Statement statement = connection.createStatement()) {
                    statement.executeQuery("SELECT 1");
                }
            });

            // Leave the connection clean, as the probe does after its scenario.
            out.cancelCopy();
            assertFalse(out.isActive());
        }
    }

    @Test
    void readAfterEnd(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            String copy = "COPY (SELECT 1) TO STDOUT";
            CopyOut out = (CopyOut) connection.startCopy(copy);

            // The single row of COPY (SELECT 1) is "1\n" (plan 4.6).
            assertArrayEquals(ONE_ROW, out.readFromCopy());
            assertNull(out.readFromCopy());
            assertFalse(out.isActive());

            // pgjdbc 42.7.13 CopyOut.readFromCopy after the end (P:8).
            assertSqlState(PSQLException.class, "55000", out::readFromCopy);
            // pgjdbc 42.7.13 CopyOut.readFromCopy(false) after the end (P:9).
            assertSqlState(PSQLException.class, "55000", () -> out.readFromCopy(false));
            // pgjdbc 42.7.13 CopyOut.cancelCopy after the end (P:10).
            assertSqlState(PSQLException.class, "55000", out::cancelCopy);
        }
    }

    @Test
    void serverErrorAtStart(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            // pgjdbc 42.7.13 CopyManager.copyOut of a missing table (P2:1).
            assertSqlState(PSQLException.class, "42P01",
                    () -> connection.startCopy("COPY missing_table_xyz TO STDOUT"));
            // pgjdbc 42.7.13 CopyManager.copyOut, the connection stays usable (P2:2).
            assertEquals("8", queryString(connection, "SELECT 8"));
        }
    }

    @Test
    void csvFormat(TestDatabase db) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            update(connection, "CREATE TABLE copy_out_csv (a int, b text)");
            update(connection, "INSERT INTO copy_out_csv VALUES (1, 'one'), (2, 'two'), "
                    + "(3, 'three'), (4, 'four')");
            String copy = "COPY (SELECT a, b FROM copy_out_csv ORDER BY a) "
                    + "TO STDOUT WITH (FORMAT csv)";
            CopyOut out = (CopyOut) connection.startCopy(copy);

            byte[] first = "1,one\n".getBytes(StandardCharsets.UTF_8);
            byte[] second = "2,two\n".getBytes(StandardCharsets.UTF_8);
            byte[] third = "3,three\n".getBytes(StandardCharsets.UTF_8);
            byte[] fourth = "4,four\n".getBytes(StandardCharsets.UTF_8);

            // pgjdbc 42.7.13 CopyManager.copyOut with FORMAT csv (P2:3).
            assertEquals(2, out.getFieldCount());
            assertEquals(0, out.getFormat());

            // pgjdbc 42.7.13 CopyOut.readFromCopy, CSV rows 1-4 (P2:4-7).
            assertArrayEquals(first, out.readFromCopy());
            assertArrayEquals(second, out.readFromCopy());
            assertArrayEquals(third, out.readFromCopy());
            assertArrayEquals(fourth, out.readFromCopy());

            // pgjdbc 42.7.13 CopyOut.readFromCopy, end of the CSV copy (P2:8).
            assertNull(out.readFromCopy());
            // pgjdbc 42.7.13 CopyOut.readFromCopy, state after the end (P2:9).
            assertFalse(out.isActive());
            assertEquals(4L, out.getHandledRowCount());
        }
    }
}