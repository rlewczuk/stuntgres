package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.Array;
import java.sql.Connection;
import java.sql.SQLException;
import java.sql.Types;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class CreateArrayOfTest {
    @Test
    void integers(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            Integer[] values = {1, null, 3};
            Array array = conn.createArrayOf("int4", values);
            try {
                assertEquals("int4", array.getBaseTypeName());
                assertEquals(Types.INTEGER, array.getBaseType());
                assertArrayEquals(values, (Integer[]) array.getArray());
            } finally {
                array.free();
            }
        }
    }

    @Test
    void strings(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            String[] values = {"a,b", "c\"d", null};
            Array array = conn.createArrayOf("text", values);
            try {
                assertArrayEquals(values, (String[]) array.getArray());
            } finally {
                array.free();
            }
        }
    }

    @Test
    void unknownType(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            SQLException error = assertSqlState("42602",
                    () -> conn.createArrayOf("nosuch", new Integer[] {1}));
            assertEquals("PSQLException", error.getClass().getSimpleName());
        }
    }

    @Test
    void nullElements(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect()) {
            Array array = conn.createArrayOf("int4", null);
            try {
                assertEquals("int4", array.getBaseTypeName());
                assertNull(array.getArray());
                assertNull(array.toString());
            } finally {
                array.free();
            }
        }
    }

    @Test
    void closedConnection(TestDatabase db) throws SQLException {
        Connection conn = db.connect();
        conn.close();
        SQLException error = assertSqlState("08003",
                () -> conn.createArrayOf("int4", new Integer[] {1}));
        assertEquals("PSQLException", error.getClass().getSimpleName());
    }
}
