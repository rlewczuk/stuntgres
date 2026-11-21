package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.time.LocalDate;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

@UnitTest
class ConversionErrorsTest {
    @Test
    void states() {
        assertEquals("22003", PSQLState.NUMERIC_VALUE_OUT_OF_RANGE.getState());
        assertEquals("", PSQLState.UNKNOWN_STATE.getState());
        assertEquals(56, PSQLState.values().length);
        assertTrue(PSQLState.isConnectionError("08006"));
        assertFalse(PSQLState.isConnectionError("57014"));
        assertFalse(PSQLState.isConnectionError(null));
    }

    @Test
    void exception() {
        PSQLException exception = new PSQLException("m", PSQLState.SYNTAX_ERROR);
        assertEquals("m", exception.getMessage());
        assertEquals("42601", exception.getSQLState());
        assertNull(exception.getCause());

        Throwable cause = new Throwable("cause");
        PSQLException caused = new PSQLException("m", PSQLState.SYNTAX_ERROR, cause);
        assertEquals("m", caused.getMessage());
        assertEquals("42601", caused.getSQLState());
        assertSame(cause, caused.getCause());

        PSQLException withoutState = new PSQLException("m", null);
        assertEquals("m", withoutState.getMessage());
        assertNull(withoutState.getSQLState());
        assertNull(withoutState.getCause());

        PSQLException causedWithoutState = new PSQLException("m", null, cause);
        assertEquals("m", causedWithoutState.getMessage());
        assertNull(causedWithoutState.getSQLState());
        assertSame(cause, causedWithoutState.getCause());
    }

    @Test
    void messages() {
        SQLException exception = ConversionErrors.badValue("int", "x");
        assertEquals(PSQLException.class, exception.getClass());
        assertEquals("22003", exception.getSQLState());
        assertEquals("Cannot read the value \"x\" as int.", exception.getMessage());

        exception = ConversionErrors.notBoolean("2");
        assertEquals(PSQLException.class, exception.getClass());
        assertEquals("42846", exception.getSQLState());
        assertEquals("Cannot convert the value \"2\" to boolean.", exception.getMessage());

        exception = ConversionErrors.badDateTime("a date", "x");
        assertEquals(PSQLException.class, exception.getClass());
        assertEquals("22007", exception.getSQLState());
        assertEquals("Cannot read the value \"x\" as a date.", exception.getMessage());

        exception = ConversionErrors.unsupportedClass(String.class, "int4");
        assertEquals(PSQLException.class, exception.getClass());
        assertEquals("22023", exception.getSQLState());
        assertEquals("A column of type int4 cannot be read as java.lang.String.",
                exception.getMessage());

        exception = ConversionErrors.wrongColumnType(LocalDate.class, "text");
        assertEquals(PSQLException.class, exception.getClass());
        assertEquals("42821", exception.getSQLState());
        assertEquals("A column of type text cannot be read as java.time.LocalDate.",
                exception.getMessage());

        exception = ConversionErrors.badParameter(new Object(), "int");
        assertEquals(PSQLException.class, exception.getClass());
        assertEquals("07006", exception.getSQLState());
        assertEquals("Cannot send a value of class java.lang.Object as int.",
                exception.getMessage());

        exception = ConversionErrors.notImplemented("getRef(int)");
        assertEquals(SQLFeatureNotSupportedException.class, exception.getClass());
        assertEquals("0A000", exception.getSQLState());
        assertEquals("The method getRef(int) is not implemented.", exception.getMessage());
    }
}
