package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGRefCursorResultSet;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class RefCursorNameTest {
    private static void ddl(Connection connection, String... statements) throws SQLException {
        for (String sql : statements) {
            try (Statement statement = connection.createStatement()) {
                statement.execute(sql);
            }
        }
    }

    @Test
    @SuppressWarnings("deprecation")
    void getRefCursor(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            ddl(connection, "CREATE FUNCTION call05_name() RETURNS refcursor LANGUAGE plpgsql "
                    + "AS $$ DECLARE c refcursor := 'rc05_name'; BEGIN "
                    + "OPEN c FOR SELECT 1 AS n; RETURN c; END $$");
            connection.setAutoCommit(false);
            try (Statement statement = connection.createStatement();
                    ResultSet rs = statement.executeQuery("SELECT call05_name()")) {
                assertTrue(rs.next());
                ResultSet inner = assertInstanceOf(ResultSet.class, rs.getObject(1));
                assertEquals(ResultSet.TYPE_SCROLL_INSENSITIVE, inner.getType());
                assertEquals(ResultSet.CONCUR_READ_ONLY, inner.getConcurrency());
                PGRefCursorResultSet named = assertInstanceOf(PGRefCursorResultSet.class, inner);
                assertEquals("rc05_name", named.getRefCursor());
                inner.close();
                PGRefCursorResultSet outer = assertInstanceOf(PGRefCursorResultSet.class, rs);
                assertNull(outer.getRefCursor());
            }
        }
    }
}