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
        assertEquals(57, PSQLState.values().length);
        assertTrue(PSQLState.isConnectionError("08006"));
        assertFalse(PSQLState.isConnectionError("57014"));
        assertFalse(PSQLState.isConnectionError(null));
    }

    @Test
    void originalStates() {
        String[][] expected = {
            {"UNKNOWN_STATE", ""},
            {"TOO_MANY_RESULTS", "0100E"},
            {"NO_DATA", "02000"},
            {"INVALID_PARAMETER_TYPE", "07006"},
            {"CONNECTION_UNABLE_TO_CONNECT", "08001"},
            {"CONNECTION_DOES_NOT_EXIST", "08003"},
            {"CONNECTION_REJECTED", "08004"},
            {"CONNECTION_FAILURE", "08006"},
            {"CONNECTION_FAILURE_DURING_TRANSACTION", "08007"},
            {"PROTOCOL_VIOLATION", "08P01"},
            {"COMMUNICATION_ERROR", "08S01"},
            {"NOT_IMPLEMENTED", "0A000"},
            {"DATA_ERROR", "22000"},
            {"STRING_DATA_RIGHT_TRUNCATION", "22001"},
            {"NUMERIC_VALUE_OUT_OF_RANGE", "22003"},
            {"BAD_DATETIME_FORMAT", "22007"},
            {"DATETIME_OVERFLOW", "22008"},
            {"DIVISION_BY_ZERO", "22012"},
            {"MOST_SPECIFIC_TYPE_DOES_NOT_MATCH", "2200G"},
            {"INVALID_PARAMETER_VALUE", "22023"},
            {"NOT_NULL_VIOLATION", "23502"},
            {"FOREIGN_KEY_VIOLATION", "23503"},
            {"UNIQUE_VIOLATION", "23505"},
            {"CHECK_VIOLATION", "23514"},
            {"EXCLUSION_VIOLATION", "23P01"},
            {"INVALID_CURSOR_STATE", "24000"},
            {"TRANSACTION_STATE_INVALID", "25000"},
            {"ACTIVE_SQL_TRANSACTION", "25001"},
            {"NO_ACTIVE_SQL_TRANSACTION", "25P01"},
            {"IN_FAILED_SQL_TRANSACTION", "25P02"},
            {"INVALID_SQL_STATEMENT_NAME", "26000"},
            {"INVALID_AUTHORIZATION_SPECIFICATION", "28000"},
            {"INVALID_PASSWORD", "28P01"},
            {"INVALID_TRANSACTION_TERMINATION", "2D000"},
            {"STATEMENT_NOT_ALLOWED_IN_FUNCTION_CALL", "2F003"},
            {"INVALID_SAVEPOINT_SPECIFICATION", "3B000"},
            {"SERIALIZATION_FAILURE", "40001"},
            {"DEADLOCK_DETECTED", "40P01"},
            {"SYNTAX_ERROR", "42601"},
            {"UNDEFINED_COLUMN", "42703"},
            {"UNDEFINED_OBJECT", "42704"},
            {"WRONG_OBJECT_TYPE", "42809"},
            {"NUMERIC_CONSTANT_OUT_OF_RANGE", "42820"},
            {"DATA_TYPE_MISMATCH", "42821"},
            {"UNDEFINED_FUNCTION", "42883"},
            {"INVALID_NAME", "42602"},
            {"DATATYPE_MISMATCH", "42804"},
            {"CANNOT_COERCE", "42846"},
            {"UNDEFINED_TABLE", "42P01"},
            {"OUT_OF_MEMORY", "53200"},
            {"OBJECT_NOT_IN_STATE", "55000"},
            {"OBJECT_IN_USE", "55006"},
            {"QUERY_CANCELED", "57014"},
            {"SYSTEM_ERROR", "60000"},
            {"IO_ERROR", "58030"},
            {"UNEXPECTED_ERROR", "99999"}
        };
        assertEquals(56, expected.length);
        PSQLState[] states = PSQLState.values();
        for (int ordinal = 0; ordinal < expected.length; ordinal++) {
            PSQLState state = states[ordinal];
            assertEquals(expected[ordinal][0], state.name());
            assertEquals(expected[ordinal][1], state.getState());
            assertEquals(ordinal, state.ordinal());
            assertSame(state, PSQLState.valueOf(expected[ordinal][0]));
        }
    }

    @Test
    void invalidCatalogState() {
        PSQLState state = PSQLState.valueOf("INVALID_CATALOG_NAME");
        assertEquals("INVALID_CATALOG_NAME", state.name());
        assertEquals("3D000", state.getState());
        assertEquals(56, state.ordinal());
        assertSame(state, PSQLState.values()[56]);
        assertSame(state, PSQLState.valueOf("INVALID_CATALOG_NAME"));
        assertEquals(57, PSQLState.values().length);
    }

    @Test
    void connectionErrorClassification() {
        assertTrue(PSQLState.isConnectionError("08001"));
        assertTrue(PSQLState.isConnectionError("08003"));
        assertTrue(PSQLState.isConnectionError("08004"));
        assertTrue(PSQLState.isConnectionError("08006"));
        assertTrue(PSQLState.isConnectionError("08007"));
        assertFalse(PSQLState.isConnectionError("08P01"));
        assertFalse(PSQLState.isConnectionError("08S01"));
        assertFalse(PSQLState.isConnectionError("57014"));
        assertFalse(PSQLState.isConnectionError(null));
        assertFalse(PSQLState.isConnectionError("3D000"));
        PSQLState state = PSQLState.valueOf("INVALID_CATALOG_NAME");
        assertFalse(PSQLState.isConnectionError(state.getState()));
    }

    @Test
    void invalidCatalogExceptions() {
        String message = "connection to server at \"127.0.0.1\", port 5432 failed: "
                + "FATAL:  database \"nope\" does not exist";
        PSQLState state = PSQLState.valueOf("INVALID_CATALOG_NAME");
        PSQLException exception = new PSQLException(message, state);
        assertEquals(PSQLException.class, exception.getClass());
        assertEquals(message, exception.getMessage());
        assertEquals("3D000", exception.getSQLState());
        assertEquals(0, exception.getErrorCode());
        assertNull(exception.getServerErrorMessage());
        assertNull(exception.getNextException());
        assertNull(exception.getCause());

        IllegalArgumentException nested = new IllegalArgumentException("nested");
        SQLException cause = new SQLException("connection cause", "08001", nested);
        PSQLException caused = new PSQLException(message, state, cause);
        assertEquals(PSQLException.class, caused.getClass());
        assertEquals(message, caused.getMessage());
        assertEquals("3D000", caused.getSQLState());
        assertEquals(0, caused.getErrorCode());
        assertNull(caused.getServerErrorMessage());
        assertNull(caused.getNextException());
        assertSame(cause, caused.getCause());
        assertSame(nested, caused.getCause().getCause());
        assertEquals("connection cause", cause.getMessage());
        assertEquals("08001", cause.getSQLState());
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
