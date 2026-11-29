package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Array;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.sql.Types;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

// PgArray on a column that is not an array: pgjdbc's text path for the get-other.tsv
// getArray rows (design section 11.4). Each method names the recorded rows it mirrors.
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class PgArrayScalarTest {
    @Test
    void compactWithoutTypelem(TestDatabase db) throws SQLException {
        // text-049, money-001, path-001: no pg_type.typelem, so 02000 before any split.
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT '($12.34)'::text, '0'::money, '((1,2),(3,4))'::path")) {
            assertTrue(rows.next());
            String[] texts = {"-12.34", "0.00", "-1,2),(3,4)"};
            for (int column = 1; column <= 3; column++) {
                Array array = rows.getArray(column);
                assertSqlState("02000", array::getBaseTypeName);
                assertSqlState("02000", array::getBaseType);
                assertSqlState("02000", array::getArray);
                assertEquals(texts[column - 1], array.toString());
            }
        }
    }

    @Test
    void nameLink(TestDatabase db) throws SQLException {
        // name-001: name has typelem "char"; the text has no delimiter, so no element.
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT 'pg_class'::name")) {
            assertTrue(rows.next());
            Array array = rows.getArray(1);
            assertEquals("char", array.getBaseTypeName());
            assertEquals(Types.CHAR, array.getBaseType());
            assertArrayEquals(new String[0], (String[]) array.getArray());
            assertEquals("pg_class", array.toString());
        }
    }

    @Test
    void pointLink(TestDatabase db) throws SQLException {
        // point-001 and point-005: point has typelem float8; "-,2" holds only the "2".
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery(
                        "SELECT '(1,2)'::point, '(1e-5,-0)'::point")) {
            assertTrue(rows.next());
            Array first = rows.getArray(1);
            assertEquals("float8", first.getBaseTypeName());
            assertEquals(Types.DOUBLE, first.getBaseType());
            assertArrayEquals(new Double[] {2.0}, (Double[]) first.getArray());
            assertEquals("-,2", first.toString());

            Array last = rows.getArray(2);
            assertEquals("float8", last.getBaseTypeName());
            assertEquals(Types.DOUBLE, last.getBaseType());
            Double[] element = (Double[]) last.getArray();
            assertEquals(1, element.length);
            // -0.0 and 0.0 are equal by ==; the recorded element keeps the sign bit.
            assertEquals(Double.doubleToRawLongBits(-0.0),
                    Double.doubleToRawLongBits(element[0]));
            assertEquals("-e-05,-0", last.toString());
        }
    }

    @Test
    void boxLink(TestDatabase db) throws SQLException {
        // box-001: box has typelem point and the ";" delimiter; the trimmed text has none.
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT '(1,2),(3,4)'::box")) {
            assertTrue(rows.next());
            Array array = rows.getArray(1);
            assertEquals("point", array.getBaseTypeName());
            assertEquals(Types.OTHER, array.getBaseType());
            assertArrayEquals(new Object[0], (Object[]) array.getArray());
            assertEquals("-,4),(1,2", array.toString());
        }
    }

    @Test
    void lineLink(TestDatabase db) throws SQLException {
        // line-001: line has typelem float8; the braced text is three elements.
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT '{1,2,3}'::line")) {
            assertTrue(rows.next());
            Array array = rows.getArray(1);
            assertEquals("float8", array.getBaseTypeName());
            assertEquals(Types.DOUBLE, array.getBaseType());
            assertArrayEquals(new Double[] {1.0, 2.0, 3.0}, (Double[]) array.getArray());
            assertEquals("{1,2,3}", array.toString());
        }
    }

    @Test
    void lsegFailure(TestDatabase db) throws SQLException {
        // lseg-001: the unbounded "[" scan of pgjdbc reads past the 13-character text.
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement();
                ResultSet rows = stmt.executeQuery("SELECT '[(1,2),(3,4)]'::lseg")) {
            assertTrue(rows.next());
            Array array = rows.getArray(1);
            assertEquals("point", array.getBaseTypeName());
            assertEquals(Types.OTHER, array.getBaseType());
            ArrayIndexOutOfBoundsException failure =
                    assertThrows(ArrayIndexOutOfBoundsException.class, array::getArray);
            assertEquals("Index 13 out of bounds for length 13", failure.getMessage());
            assertEquals("[(1,2),(3,4)]", array.toString());
        }
    }
}
