package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.UnitTest;

@UnitTest
class PSQLSavepointTest {
    @Test
    void pgNames() throws SQLException {
        assertEquals("JDBC_SAVEPOINT_3", new PSQLSavepoint(3).getPGName());
        assertEquals("\"a\"\"b\"", new PSQLSavepoint("a\"b").getPGName());
    }

    @Test
    void namedAndUnnamedAccessors() throws SQLException {
        PSQLSavepoint named = new PSQLSavepoint("my sp");
        assertEquals("my sp", named.getSavepointName());
        assertPsqlState("42809", named::getSavepointId);

        PSQLSavepoint unnamed = new PSQLSavepoint(7);
        assertEquals(7, unnamed.getSavepointId());
        assertPsqlState("42809", unnamed::getSavepointName);
    }

    @Test
    void invalidate() throws SQLException {
        PSQLSavepoint unnamed = new PSQLSavepoint(1);
        unnamed.invalidate();
        unnamed.invalidate();
        assertPsqlState("3B000", unnamed::getPGName);
        assertPsqlState("3B000", unnamed::getSavepointId);
        assertPsqlState("3B000", unnamed::getSavepointName);

        PSQLSavepoint named = new PSQLSavepoint("gone");
        named.invalidate();
        named.invalidate();
        assertPsqlState("3B000", named::getPGName);
        assertPsqlState("3B000", named::getSavepointId);
        assertPsqlState("3B000", named::getSavepointName);
    }

    private static void assertPsqlState(String state, Executable call) {
        assertEquals("PSQLException", assertSqlState(state, call).getClass().getSimpleName());
    }
}