package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.BatchUpdateException;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;

@UnitTest
class JdbcAssertsTest {
    @Test
    void matchingStateReturnsTheException() {
        SQLException thrown = new SQLException("matching failure", "23505");

        assertSame(thrown, JdbcAsserts.assertSqlState("23505", () -> {
            throw thrown;
        }));
    }

    @Test
    void wrongStateFails() {
        SQLException thrown = new SQLException("wrong state failure", "22012");

        AssertionError failure = assertThrows(AssertionError.class,
            () -> JdbcAsserts.assertSqlState("23505", () -> {
                throw thrown;
            }));
        assertDiagnosticContains(failure, "23505", "java.sql.SQLException", "SQLState=22012",
            "wrong state failure");
        assertSame(thrown, failure.getCause());
    }

    @Test
    void noExceptionFails() {
        AssertionError failure = assertThrows(AssertionError.class,
            () -> JdbcAsserts.assertSqlState("23505", () -> {}));

        assertDiagnosticContains(failure, "23505", "no exception was thrown", "class=<none>",
            "SQLState=<none>", "message=<none>");
        assertNull(failure.getCause());
    }

    @Test
    void nonSqlExceptionFails() {
        IllegalStateException thrown = new IllegalStateException("not a SQL failure");

        AssertionError failure = assertThrows(AssertionError.class,
            () -> JdbcAsserts.assertSqlState("23505", () -> {
                throw thrown;
            }));
        assertDiagnosticContains(failure, "23505", "java.lang.IllegalStateException",
            "SQLState=<none>", "not a SQL failure");
        assertSame(thrown, failure.getCause());
    }

    @Test
    void typedFormChecksTheClass() {
        BatchUpdateException thrown =
            new BatchUpdateException("batch failure", "23505", new int[0]);
        Executable action = () -> {
            throw thrown;
        };

        AssertionError failure = assertThrows(AssertionError.class,
            () -> JdbcAsserts.assertSqlState(SQLException.class, "23505", action));
        assertDiagnosticContains(failure, "java.sql.SQLException", "java.sql.BatchUpdateException",
            "SQLState=23505", "batch failure");
        assertSame(thrown, failure.getCause());

        BatchUpdateException actual = JdbcAsserts.assertSqlState(
            BatchUpdateException.class, "23505", action);
        assertSame(thrown, actual);
        assertSame(thrown, JdbcAsserts.assertSqlState("23505", action));
    }

    private static void assertDiagnosticContains(AssertionError failure, String... fragments) {
        String message = failure.getMessage();
        for (String fragment : fragments) {
            assertTrue(message != null && message.contains(fragment),
                () -> "Missing diagnostic fragment '" + fragment + "' in: " + message);
        }
    }
}
