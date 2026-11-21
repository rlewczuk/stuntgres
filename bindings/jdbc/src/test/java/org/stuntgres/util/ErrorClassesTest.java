package org.stuntgres.util;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.sql.SQLException;
import java.sql.SQLWarning;
import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.IntFunction;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

/** Connection-free contracts for durable server diagnostics and their JDBC wrappers. */
@UnitTest
class ErrorClassesTest {
    @Test
    void allFieldsAreRead() {
        assertAllFields(new ServerErrorMessage(allFields()::get));
    }

    @Test
    void missingFieldsAreNullOrZero() {
        ServerErrorMessage empty = error();
        assertNull(empty.getSQLState());
        assertNull(empty.getMessage());
        assertNull(empty.getSeverity());
        assertNull(empty.getDetail());
        assertNull(empty.getHint());
        assertNull(empty.getWhere());
        assertNull(empty.getSchema());
        assertNull(empty.getTable());
        assertNull(empty.getColumn());
        assertNull(empty.getDatatype());
        assertNull(empty.getConstraint());
        assertNull(empty.getFile());
        assertNull(empty.getRoutine());
        assertNull(empty.getInternalQuery());
        assertEquals(0, empty.getPosition());
        assertEquals(0, empty.getInternalPosition());
        assertEquals(0, empty.getLine());

        // CORE 4.1 requires zero, unlike pgjdbc's NumberFormatException for these inputs.
        for (String raw : new String[] {"bad", "", "2147483648", "-2147483649"}) {
            ServerErrorMessage invalid = error("P", raw, "p", raw, "L", raw);
            assertEquals(0, invalid.getPosition(), raw);
            assertEquals(0, invalid.getInternalPosition(), raw);
            assertEquals(0, invalid.getLine(), raw);
        }
        assertEquals("\n  Position: bad", error("P", "bad").toString());
        assertEquals("\n  Position: ", error("P", "").toString());
        assertEquals("\n  Position: 2147483648", error("P", "2147483648").toString());
    }

    @Test
    void toStringLayout() {
        // pgjdbc 42.7.13 ServerErrorMessage.toString(), PSQLException(error, false):
        // pgjdbc-probe-2.log:3-42 and pgjdbc-probe-3.log:43-68 in this part's tmp dir.
        ServerErrorMessage full = new ServerErrorMessage(allFields()::get);
        assertEquals("ERROR: m\n  Detail: d\n  Hint: h\n  Position: 7\n  Where: w",
                full.toString());
        assertEquals("ERROR: m", full.getNonSensitiveErrorMessage());
        assertEquals("ERROR: m\n  Detail: d\n  Hint: h\n  Position: 7\n  Where: w",
                error("S", "ERROR", "M", "m", "D", "d", "H", "h", "P", "7", "W", "w")
                        .toString());
        assertEquals("ERROR: m", error("S", "ERROR", "M", "m").toString());
        assertEquals("", error().toString());
        assertEquals("", error().getNonSensitiveErrorMessage());
        assertEquals("m", error("M", "m").toString());
        assertEquals("m", error("M", "m").getNonSensitiveErrorMessage());
        assertEquals("ERROR: ", error("S", "ERROR").toString());
        assertEquals("ERROR: ", error("S", "ERROR").getNonSensitiveErrorMessage());
        ServerErrorMessage internal = error("S", "ERROR", "M", "m", "p", "9",
                "q", "SELECT internal", "F", "source.c", "L", "42", "R", "routine_name");
        assertEquals("ERROR: m", internal.toString());
        assertEquals("ERROR: m", internal.getNonSensitiveErrorMessage());
        assertEquals("ERROR: m\n  Position: 0",
                error("S", "ERROR", "M", "m", "P", "0").toString());
        ServerErrorMessage leading = error("S", "ERROR", "M", "m", "P", "007");
        assertEquals("ERROR: m\n  Position: 007", leading.toString());
        assertEquals(7, leading.getPosition());
        assertEquals("m", error("V", "ERROR", "M", "m").toString());
        assertEquals("m", error("V", "ERROR", "M", "m").getNonSensitiveErrorMessage());
        assertNull(error("V", "ERROR", "M", "m").getSeverity());
        assertEquals(": ", error("S", "", "M", "").toString());
        assertEquals(": ", error("S", "", "M", "").getNonSensitiveErrorMessage());
        assertEquals("ERROR: m\n  Detail: \n  Hint: \n  Where: ",
                error("S", "ERROR", "M", "m", "D", "", "H", "", "W", "").toString());
    }

    @Test
    void exceptionFromServerError() {
        ServerErrorMessage server = new ServerErrorMessage(allFields()::get);
        PSQLException defaultDetail = new PSQLException(server);
        PSQLException explicitDetail = new PSQLException(server, true);
        PSQLException brief = new PSQLException(server, false);
        for (PSQLException exception : new PSQLException[] {defaultDetail, explicitDetail}) {
            assertEquals("ERROR: m\n  Detail: d\n  Hint: h\n  Position: 7\n  Where: w",
                    exception.getMessage());
            assertEquals("22023", exception.getSQLState());
            assertEquals(0, exception.getErrorCode());
            assertSame(server, exception.getServerErrorMessage());
            assertNull(exception.getCause());
        }
        assertEquals("ERROR: m", brief.getMessage());
        assertEquals("22023", brief.getSQLState());
        assertEquals(0, brief.getErrorCode());
        assertSame(server, brief.getServerErrorMessage());
    }

    @Test
    void clientSideException() {
        IllegalArgumentException cause = new IllegalArgumentException("client cause");
        PSQLException plain = new PSQLException("msg", PSQLState.INVALID_PARAMETER_VALUE);
        PSQLException caused = new PSQLException("msg", PSQLState.INVALID_PARAMETER_VALUE,
                cause);
        for (PSQLException exception : new PSQLException[] {plain, caused}) {
            assertEquals("msg", exception.getMessage());
            assertEquals("22023", exception.getSQLState());
            assertEquals(0, exception.getErrorCode());
            assertNull(exception.getServerErrorMessage());
        }
        assertNull(plain.getCause());
        assertSame(cause, caused.getCause());
        PSQLException nullState = new PSQLException("msg", (PSQLState) null);
        PSQLException nullStateCaused = new PSQLException("msg", null, cause);
        for (PSQLException exception : new PSQLException[] {nullState, nullStateCaused}) {
            assertEquals("msg", exception.getMessage());
            assertNull(exception.getSQLState());
            assertEquals(0, exception.getErrorCode());
            assertNull(exception.getServerErrorMessage());
        }
        assertNull(nullState.getCause());
        assertSame(cause, nullStateCaused.getCause());
    }

    @Test
    void warning() {
        ServerErrorMessage notice = error("S", "NOTICE", "C", "01000", "M", "m",
                "D", "private detail", "H", "private hint");
        PSQLWarning warning = new PSQLWarning(notice);
        assertEquals("m", warning.getMessage());
        assertEquals("01000", warning.getSQLState());
        assertEquals(0, warning.getErrorCode());
        assertSame(notice, warning.getServerErrorMessage());
        assertNull(warning.getCause());
        assertNull(warning.getNextWarning());
        assertNull(new PSQLWarning(error()).getMessage());
        assertEquals("", new PSQLWarning(error("M", "")).getMessage());
    }

    @Test
    void serializable() throws Exception {
        PSQLException original = new PSQLException(new ServerErrorMessage(allFields()::get));
        original.initCause(new IllegalArgumentException("server cause"));
        original.setNextException(new PSQLException("next", PSQLState.INVALID_PARAMETER_VALUE));
        PSQLException copy = roundTrip(original, PSQLException.class);
        assertNotSame(original, copy);
        assertNotSame(original.getServerErrorMessage(), copy.getServerErrorMessage());
        assertAllFields(copy.getServerErrorMessage());
        assertEquals("ERROR: m\n  Detail: d\n  Hint: h\n  Position: 7\n  Where: w",
                copy.getMessage());
        assertEquals("22023", copy.getSQLState());
        assertEquals(0, copy.getErrorCode());
        assertEquals("ERROR: m", copy.getServerErrorMessage().getNonSensitiveErrorMessage());
        assertInstanceOf(IllegalArgumentException.class, copy.getCause());
        assertEquals("server cause", copy.getCause().getMessage());
        PSQLException next = assertInstanceOf(PSQLException.class, copy.getNextException());
        assertEquals("next", next.getMessage());
        assertEquals("22023", next.getSQLState());
        assertNull(next.getServerErrorMessage());
        assertNull(next.getNextException());
    }

    @Test
    void snapshotReadsExactlyOnceAndOutlivesCallback() throws Exception {
        Map<Integer, String> fields = allFields();
        Map<Integer, Integer> reads = new HashMap<>();
        AtomicBoolean readable = new AtomicBoolean(true);
        // IntFunction is deliberately not Serializable; retaining it must not be necessary.
        IntFunction<String> callback = code -> {
            assertTrue(readable.get(), "callback reused after construction");
            assertTrue("SVCMDHPpqWstcdnFLR".indexOf(code) >= 0, "unexpected field code");
            reads.merge(code, 1, Integer::sum);
            return fields.get(code);
        };
        ServerErrorMessage snapshot = new ServerErrorMessage(callback);
        assertEquals(18, reads.size());
        for (int code : "SVCMDHPpqWstcdnFLR".chars().toArray()) {
            assertEquals(Integer.valueOf(1), reads.get(code));
        }
        readable.set(false);
        fields.replaceAll((code, value) -> "changed");
        fields.clear();
        assertAllFields(snapshot);
        assertEquals("ERROR: m\n  Detail: d\n  Hint: h\n  Position: 7\n  Where: w",
                snapshot.toString());
        assertEquals("ERROR: m", snapshot.getNonSensitiveErrorMessage());
        assertAllFields(roundTrip(snapshot, ServerErrorMessage.class));
        assertEquals(18, reads.values().stream().mapToInt(Integer::intValue).sum());
    }

    @Test
    void inheritedCauseAndChains() {
        PSQLException exception = new PSQLException(error("M", "m"));
        Throwable cause = new IllegalStateException("cause");
        exception.initCause(cause);
        SQLException next = new SQLException("next", "22000");
        SQLException last = new SQLException("last", "22001");
        exception.setNextException(next);
        exception.setNextException(last);
        assertSame(cause, exception.getCause());
        assertSame(next, exception.getNextException());
        assertSame(last, next.getNextException());
        assertNull(last.getNextException());
    }

    @Test
    void warningSerializationPreservesSnapshotCauseAndChain() throws Exception {
        PSQLWarning warning = new PSQLWarning(error("S", "NOTICE", "C", "01000",
                "M", "m", "D", "private detail", "H", "private hint"));
        IllegalStateException cause = new IllegalStateException("notice cause");
        SQLWarning next = new PSQLWarning(error("S", "NOTICE", "C", "01001", "M", "next"));
        SQLWarning last = new SQLWarning("last", "01002", 3);
        warning.initCause(cause);
        warning.setNextWarning(next);
        warning.setNextWarning(last);
        assertSame(cause, warning.getCause());
        assertSame(next, warning.getNextWarning());
        assertSame(last, next.getNextWarning());
        PSQLWarning copy = roundTrip(warning, PSQLWarning.class);
        assertEquals("m", copy.getMessage());
        assertEquals("01000", copy.getSQLState());
        assertEquals(0, copy.getErrorCode());
        assertEquals("NOTICE", copy.getServerErrorMessage().getSeverity());
        assertEquals("m", copy.getServerErrorMessage().getMessage());
        assertEquals("01000", copy.getServerErrorMessage().getSQLState());
        assertEquals("private detail", copy.getServerErrorMessage().getDetail());
        assertEquals("private hint", copy.getServerErrorMessage().getHint());
        assertInstanceOf(IllegalStateException.class, copy.getCause());
        assertEquals("notice cause", copy.getCause().getMessage());
        PSQLWarning copiedNext = assertInstanceOf(PSQLWarning.class, copy.getNextWarning());
        assertEquals("next", copiedNext.getMessage());
        assertEquals("01001", copiedNext.getSQLState());
        assertEquals("next", copiedNext.getServerErrorMessage().getMessage());
        SQLWarning copiedLast = copiedNext.getNextWarning();
        assertEquals("last", copiedLast.getMessage());
        assertEquals("01002", copiedLast.getSQLState());
        assertEquals(3, copiedLast.getErrorCode());
        assertNull(copiedLast.getNextWarning());
    }

    private static ServerErrorMessage error(String... pairs) {
        Map<Integer, String> fields = new HashMap<>();
        for (int i = 0; i < pairs.length; i += 2) {
            fields.put((int) pairs[i].charAt(0), pairs[i + 1]);
        }
        return new ServerErrorMessage(fields::get);
    }

    private static Map<Integer, String> allFields() {
        Map<Integer, String> fields = new HashMap<>();
        fields.put((int) 'S', "ERROR");
        fields.put((int) 'V', "ERROR");
        fields.put((int) 'C', "22023");
        fields.put((int) 'M', "m");
        fields.put((int) 'D', "d");
        fields.put((int) 'H', "h");
        fields.put((int) 'P', "7");
        fields.put((int) 'p', "9");
        fields.put((int) 'q', "SELECT internal");
        fields.put((int) 'W', "w");
        fields.put((int) 's', "schema_name");
        fields.put((int) 't', "table_name");
        fields.put((int) 'c', "column_name");
        fields.put((int) 'd', "datatype_name");
        fields.put((int) 'n', "constraint_name");
        fields.put((int) 'F', "source.c");
        fields.put((int) 'L', "42");
        fields.put((int) 'R', "routine_name");
        return fields;
    }

    private static void assertAllFields(ServerErrorMessage error) {
        assertEquals("22023", error.getSQLState());
        assertEquals("m", error.getMessage());
        assertEquals("ERROR", error.getSeverity());
        assertEquals("d", error.getDetail());
        assertEquals("h", error.getHint());
        assertEquals(7, error.getPosition());
        assertEquals("w", error.getWhere());
        assertEquals("schema_name", error.getSchema());
        assertEquals("table_name", error.getTable());
        assertEquals("column_name", error.getColumn());
        assertEquals("datatype_name", error.getDatatype());
        assertEquals("constraint_name", error.getConstraint());
        assertEquals("source.c", error.getFile());
        assertEquals(42, error.getLine());
        assertEquals("routine_name", error.getRoutine());
        assertEquals("SELECT internal", error.getInternalQuery());
        assertEquals(9, error.getInternalPosition());
    }

    private static <T> T roundTrip(T value, Class<T> type) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(value);
        }
        try (ObjectInputStream in = new ObjectInputStream(
                new ByteArrayInputStream(bytes.toByteArray()))) {
            return type.cast(in.readObject());
        }
    }
}
