package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.InputStream;
import java.io.Reader;
import java.lang.reflect.InvocationTargetException;
import java.math.BigDecimal;
import java.sql.Array;
import java.sql.Connection;
import java.sql.Date;
import java.sql.NClob;
import java.sql.Ref;
import java.sql.ResultSet;
import java.sql.RowId;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLType;
import java.sql.SQLXML;
import java.sql.Statement;
import java.sql.Time;
import java.sql.Timestamp;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class RsReadOnlyUpdatesTest {
    private static final String QUERY = "SELECT i AS val, NULL::int4 AS absent "
            + "FROM (VALUES (41), (42)) AS t(i) ORDER BY i";

    @Test
    void everyImplementedUpdateIsRefused(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = readOnly(conn);
                ResultSet rows = stmt.executeQuery(QUERY)) {
            firstRow(rows);
            Class<?> index = int.class;
            Class<?> label = String.class;
            List<Update> updates = List.of(
                    new Update("updateNull", index),
                    new Update("updateBoolean", index, boolean.class),
                    new Update("updateByte", index, byte.class),
                    new Update("updateShort", index, short.class),
                    new Update("updateInt", index, int.class),
                    new Update("updateLong", index, long.class),
                    new Update("updateFloat", index, float.class),
                    new Update("updateDouble", index, double.class),
                    new Update("updateBigDecimal", index, BigDecimal.class),
                    new Update("updateString", index, String.class),
                    new Update("updateBytes", index, byte[].class),
                    new Update("updateDate", index, Date.class),
                    new Update("updateTime", index, Time.class),
                    new Update("updateTimestamp", index, Timestamp.class),
                    new Update("updateAsciiStream", index, InputStream.class, int.class),
                    new Update("updateBinaryStream", index, InputStream.class, int.class),
                    new Update("updateCharacterStream", index, Reader.class, int.class),
                    new Update("updateObject", index, Object.class, int.class),
                    new Update("updateObject", index, Object.class),
                    new Update("updateArray", index, Array.class),
                    new Update("updateSQLXML", index, SQLXML.class),
                    new Update("updateNull", label),
                    new Update("updateBoolean", label, boolean.class),
                    new Update("updateByte", label, byte.class),
                    new Update("updateShort", label, short.class),
                    new Update("updateInt", label, int.class),
                    new Update("updateLong", label, long.class),
                    new Update("updateFloat", label, float.class),
                    new Update("updateDouble", label, double.class),
                    new Update("updateBigDecimal", label, BigDecimal.class),
                    new Update("updateString", label, String.class),
                    new Update("updateBytes", label, byte[].class),
                    new Update("updateDate", label, Date.class),
                    new Update("updateTime", label, Time.class),
                    new Update("updateTimestamp", label, Timestamp.class),
                    new Update("updateAsciiStream", label, InputStream.class, int.class),
                    new Update("updateBinaryStream", label, InputStream.class, int.class),
                    new Update("updateCharacterStream", label, Reader.class, int.class),
                    new Update("updateObject", label, Object.class, int.class),
                    new Update("updateObject", label, Object.class),
                    new Update("updateArray", label, Array.class),
                    new Update("updateSQLXML", label, SQLXML.class));
            assertAll(updates.stream().map(update -> () ->
                    assertPgFailure("24000", () -> update.invoke(rows))));
            assertUnchanged(rows);
        }
    }

    @Test
    void rowOperations(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = readOnly(conn);
                ResultSet rows = stmt.executeQuery(QUERY)) {
            firstRow(rows);
            assertAll(
                    () -> assertPgFailure("24000", rows::insertRow),
                    () -> assertPgFailure("24000", rows::updateRow),
                    () -> assertPgFailure("24000", rows::deleteRow),
                    () -> assertPgFailure("24000", rows::refreshRow),
                    rows::cancelRowUpdates,
                    () -> assertPgFailure("24000", rows::moveToInsertRow),
                    () -> assertPgFailure("24000", rows::moveToCurrentRow));
            assertUnchanged(rows);
        }
    }

    @Test
    void rowFlags(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = readOnly(conn);
                ResultSet rows = stmt.executeQuery(QUERY)) {
            firstRow(rows);
            assertAll(() -> assertFalse(rows.rowUpdated()), () -> assertFalse(rows.rowInserted()),
                    () -> assertFalse(rows.rowDeleted()));
            assertUnchanged(rows);
        }
    }

    @Test
    void rejectedUpdates(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = readOnly(conn);
                ResultSet rows = stmt.executeQuery(QUERY)) {
            firstRow(rows);
            assertAll(List.of(
                    new Update("updateRef", int.class, Ref.class),
                    new Update("updateRef", String.class, Ref.class),
                    new Update("updateRowId", int.class, RowId.class),
                    new Update("updateRowId", String.class, RowId.class),
                    new Update("updateNString", int.class, String.class),
                    new Update("updateNClob", String.class, NClob.class),
                    new Update("updateBlob", int.class, InputStream.class),
                    new Update("updateBlob", String.class, InputStream.class, long.class),
                    new Update("updateObject", int.class, Object.class, SQLType.class),
                    new Update("updateObject", String.class, Object.class, SQLType.class, int.class))
                    .stream().map(update -> () -> assertSqlState(
                            SQLFeatureNotSupportedException.class, "0A000",
                            () -> update.invoke(rows))));
            assertUnchanged(rows);
        }
    }

    @Test
    void closed(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = readOnly(conn)) {
            ResultSet closed;
            try (ResultSet rows = stmt.executeQuery(QUERY)) {
                firstRow(rows);
                closed = rows;
            }
            assertTrue(closed.isClosed());
            assertPgFailure("55000", () -> closed.updateInt(1, 99));
        }
    }

    private static Statement readOnly(Connection connection) throws SQLException {
        return connection.createStatement(ResultSet.TYPE_FORWARD_ONLY, ResultSet.CONCUR_READ_ONLY);
    }

    private static void firstRow(ResultSet rows) throws SQLException {
        assertEquals(ResultSet.CONCUR_READ_ONLY, rows.getConcurrency());
        assertTrue(rows.next());
        assertEquals(41, rows.getInt("val"));
        assertEquals(0, rows.getInt("absent"));
        assertTrue(rows.wasNull());
    }

    private static void assertUnchanged(ResultSet rows) throws SQLException {
        assertFalse(rows.isClosed());
        assertEquals(1, rows.getRow());
        assertTrue(rows.wasNull());
        assertEquals(41, rows.getInt("val"));
        assertFalse(rows.wasNull());
        assertTrue(rows.next());
        assertEquals(42, rows.getInt("val"));
        assertFalse(rows.next());
    }

    private static void assertPgFailure(String state, Executable call) {
        SQLException failure = assertSqlState(state, call);
        assertEquals("PSQLException", failure.getClass().getSimpleName());
    }

    private record Update(String name, Class<?>... types) {
        void invoke(ResultSet rows) throws Throwable {
            Object[] arguments = new Object[types.length];
            arguments[0] = types[0] == int.class ? 1 : "val";
            for (int i = 1; i < types.length; i++) {
                if (types[i].isPrimitive()) {
                    Object defaults = java.lang.reflect.Array.newInstance(types[i], 1);
                    arguments[i] = java.lang.reflect.Array.get(defaults, 0);
                }
            }
            try {
                ResultSet.class.getMethod(name, types).invoke(rows, arguments);
            } catch (InvocationTargetException failure) {
                throw failure.getCause();
            }
        }
    }
}
