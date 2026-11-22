package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLWarning;
import java.util.HashMap;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqFixtures;
import org.stuntgres.pq.PqNotice;
import org.stuntgres.pq.PqResult;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLWarning;
import org.stuntgres.util.ServerErrorMessage;

/** Consumer-visible mapping, ownership and inherited JDBC chain contracts, without a connection. */
@UnitTest
class ErrorsTest {
    @Test
    void serverErrorWithState() {
        PqResult simple = PqFixtures.error(Map.of('S', "ERROR", 'C', "23505",
                'M', "duplicate key", 'D', "Key (id)=(1) already exists."), "different text\n");
        clientShape(Errors.server(simple, true), PSQLException.class, "23505",
                "ERROR: duplicate key\n  Detail: Key (id)=(1) already exists.");
        Map<Character, String> fields = allFields("ERROR", "23505", "duplicate key");
        PqResult result = PqFixtures.error(fields, "different library formatting\n");
        PSQLException detailed = Errors.server(result, true);
        PSQLException brief = Errors.server(result, false);
        fresh(detailed, PSQLException.class, "23505", "ERROR: duplicate key\n  Detail: detail é"
                + "\n  Hint: retry\n  Position: 7\n  Where: during insert", null);
        fresh(brief, PSQLException.class, "23505", "ERROR: duplicate key", null);
        fields.replaceAll((code, value) -> "changed");
        fields.clear();
        PqFixtures.error(Map.of('C', "22023", 'M', "later error"), "later\n");
        snapshot(detailed.getServerErrorMessage(), "ERROR", "23505", "duplicate key");
        snapshot(brief.getServerErrorMessage(), "ERROR", "23505", "duplicate key");
        assertNotSame(detailed.getServerErrorMessage(), brief.getServerErrorMessage());
        assertEquals("ERROR", result.errorField('V'));
        PSQLException sparse = Errors.server(PqFixtures.error(Map.of('C', "23505"), ""), true);
        assertNull(sparse.getServerErrorMessage().getMessage());
        assertNull(sparse.getServerErrorMessage().getSeverity());
        assertNull(sparse.getServerErrorMessage().getDetail());
        absentOptionals(sparse.getServerErrorMessage());
        PSQLException empty = Errors.server(PqFixtures.error(
                Map.of('S', "ERROR", 'C', "23505", 'M', "", 'D', ""), "ignored"), true);
        assertEquals("ERROR: \n  Detail: ", empty.getMessage());
        assertEquals("", empty.getServerErrorMessage().getMessage());
        assertEquals("", empty.getServerErrorMessage().getDetail());
        PSQLException localized = Errors.server(PqFixtures.error(Map.of('S', "ERREUR",
                'V', "ERROR", 'C', "23505", 'M', "duplicate key"), "ignored"), false);
        assertEquals("ERREUR: duplicate key", localized.getMessage());
        assertEquals("ERREUR", localized.getServerErrorMessage().getSeverity());
    }

    @Test
    void serverErrorWithoutState() {
        PqResult result = PqFixtures.error(Map.of('S', "ERROR", 'M', "not the library message"),
                "server closed the connection unexpectedly\n\n");
        client(Errors.server(result, true), PSQLException.class, "08006",
                "server closed the connection unexpectedly", null);
        client(Errors.server(result, false), PSQLException.class, "08006",
                "server closed the connection unexpectedly", null);
    }

    @Test
    void warningFromNotice() {
        Map<Character, String> fields = allFields("NOTICE", "01000", "notice é");
        PqNotice notice = PqFixtures.notice(fields, "NOTICE:  different formatted text\n");
        SQLWarning warning = Errors.warning(notice);
        fresh(warning, PSQLWarning.class, "01000", "notice é", null);
        assertNull(warning.getNextWarning());
        fields.replaceAll((code, value) -> "changed");
        fields.clear();
        PqFixtures.notice(Map.of('M', "later notice"), "later\n");
        snapshot(((PSQLWarning) warning).getServerErrorMessage(), "NOTICE", "01000", "notice é");
        assertEquals("NOTICE", notice.field('V'));
        SQLWarning absent = Errors.warning(PqFixtures.notice(Map.of(), "not a primary message"));
        fresh(absent, PSQLWarning.class, null, null, null);
        ServerErrorMessage sparse = ((PSQLWarning) absent).getServerErrorMessage();
        assertNull(sparse.getSQLState());
        assertNull(sparse.getMessage());
        assertNull(sparse.getSeverity());
        assertNull(sparse.getDetail());
        absentOptionals(sparse);
        SQLWarning empty = Errors.warning(PqFixtures.notice(Map.of('M', "", 'D', ""), "ignored"));
        assertEquals("", empty.getMessage());
        assertEquals("", ((PSQLWarning) empty).getServerErrorMessage().getDetail());
    }

    @Test
    void pqKinds() {
        Object[][] cases = {
            {PqException.NOT_LOADED, "the native library is not loaded", "08001"},
            {PqException.LOAD_FAILED, "loading the selected library failed", "08001"},
            {PqException.UNSUPPORTED_PLATFORM, "unsupported platform for this library", "08001"},
            {PqException.OUT_OF_MEMORY, "out of memory in the native shim (128 bytes)", "53200"},
            {PqException.CLOSED, "the cancel handle is closed", "08003"},
            {PqException.BAD_ARGUMENT, "the statement contains a NUL character", "22023"},
            {PqException.TOO_LARGE, "a value of 2147483648 bytes does not fit in a Java array",
                "53200"},
            {PqException.CALL_FAILED, "sending the statement failed: disconnected", "08006"},
            {PqException.CONNECT_FAILED, "connection to server at \"127.0.0.1\", port 5432 failed: "
                + "FATAL:  database \"nope\" does not exist", "3D000"},
            {PqException.UNSUPPORTED, "the loaded library does not provide PQclosePrepared", "0A000"}
        };
        for (Object[] row : cases) {
            int kind = (Integer) row[0];
            mapped(kind, (String) row[1], (String) row[2],
                    kind == PqException.UNSUPPORTED
                            ? SQLFeatureNotSupportedException.class : PSQLException.class);
        }
        mapped(PqException.CONNECT_FAILED, "FATAL:  password authentication failed for user \"u\"",
                "28P01", PSQLException.class);
        mapped(PqException.CONNECT_FAILED, "FATAL:  invalid value for parameter \"DateStyle\"",
                "22023", PSQLException.class);
        mapped(PqException.CONNECT_FAILED, "timeout expired", "08001", PSQLException.class);
        mapped(PqException.BAD_ARGUMENT, "", "22023", PSQLException.class);
        mapped(PqException.CALL_FAILED, null, "08006", PSQLException.class);
    }

    @Test
    void connectFailurePatterns() {
        String[][] cases = {
            {"connection to server at \"127.0.0.1\", port 5432 failed: FATAL:  database \"nope\""
                + " does not exist", "3D000"},
            {"connection to server at \"127.0.0.1\", port 5432 failed: FATAL:  password"
                + " authentication failed for user \"u\"", "28P01"},
            {"FATAL:  role \"u\" does not exist", "28000"},
            {"FATAL:  role \"u\" is not permitted to log in", "28000"},
            {"FATAL:  invalid value for parameter \"DateStyle\": \"bogus\"", "22023"},
            {"FATAL:  too many connections", "08004"},
            {"connection refused", "08001"}, {"timeout expired", "08001"},
            {"missing \"=\" after \"this\" in connection info string", "08001"}, {"", "08001"},
            {"database \"nope\" does not exist", "08001"},
            {"FATAL: database \"nope\" exists", "08004"},
            {"FATAL: database nope does not exist", "08004"},
            {"password authentication failed", "08001"},
            {"FATAL: password authentication succeeded", "08004"},
            {"role \"u\" does not exist", "08001"},
            {"FATAL: role \"u\" exists", "08004"}, {"FATAL: role u does not exist", "08004"},
            {"is not permitted to log in", "08001"}, {"FATAL: is permitted to log in", "08004"},
            {"invalid value for parameter", "08001"}, {"FATAL: invalid value for option", "08004"},
            {"fatal: database \"nope\" does not exist", "08001"},
            {"FATAL: password authentication failed; database \"nope\" does not exist; role \"u\""
                + " does not exist; is not permitted to log in; invalid value for parameter",
                "3D000"},
            {"FATAL: password authentication failed; role \"u\" does not exist;"
                + " is not permitted to log in; invalid value for parameter", "28P01"},
            {"FATAL: role \"u\" does not exist; invalid value for parameter", "28000"},
            {"FATAL: invalid value for parameter; is not permitted to log in", "28000"},
            {"FATAL: erreur inconnue", "08004"}
        };
        for (String[] row : cases) {
            client(Errors.connectFailure(row[0]), PSQLException.class, row[1], row[0], null);
        }
    }

    @Test
    void factories() {
        primaryFactories();
        client(Errors.columnIndex(3, 2), PSQLException.class, "22023",
                "The column index is out of range: 3, number of columns: 2.", null);
        client(Errors.columnIndex(-1, 0), PSQLException.class, "22023",
                "The column index is out of range: -1, number of columns: 0.", null);
        client(Errors.columnIndex(1, 2), PSQLException.class, "22023",
                "The column index is out of range: 1, number of columns: 2.", null);
        client(Errors.parameterIndex(0, 2), PSQLException.class, "22023",
                "The parameter index is out of range: 0, number of parameters: 2.", null);
        client(Errors.parameterIndex(-1, 0), PSQLException.class, "22023",
                "The parameter index is out of range: -1, number of parameters: 0.", null);
        client(Errors.parameterIndex(1, 2), PSQLException.class, "22023",
                "The parameter index is out of range: 1, number of parameters: 2.", null);
        client(Errors.invalidValue("fetchDirection", 1002), PSQLException.class, "22023",
                "Invalid value for fetchDirection: 1002.", null);
        client(Errors.invalidValue("maxRows", null), PSQLException.class, "22023",
                "Invalid value for maxRows: null.", null);
        assertNotSame(Errors.closedConnection(), Errors.closedConnection());
    }

    @Test
    void fixtures() {
        Map<Character, String> fields = new HashMap<>(Map.of('S', "ERROR", 'V', "ERROR",
                'C', "23505", 'M', "duplicate é", 'D', ""));
        fields.put('H', null);
        PqResult error = PqFixtures.error(fields, "ERROR:  supplied é\n\n");
        fields.clear();
        header(error, 7, "", "", "ERROR:  supplied é");
        assertEquals("ERROR", error.errorField('S'));
        assertEquals("ERROR", error.errorField('V'));
        assertEquals("23505", error.sqlState());
        assertEquals("duplicate é", error.errorField('M'));
        assertEquals("", error.errorField('D'));
        assertNull(error.errorField('H'));
        assertNull(PqFixtures.error(Map.of('M', "only primary"), "library").sqlState());
        fields.putAll(Map.of('S', "NOTICE", 'V', "NOTICE", 'C', "01000", 'M', "notice é", 'D', ""));
        PqNotice notice = PqFixtures.notice(fields, "NOTICE:  notice é\n\n");
        fields.clear();
        assertEquals("NOTICE", notice.field('S'));
        assertEquals("NOTICE", notice.field('V'));
        assertEquals("01000", notice.field('C'));
        assertEquals("notice é", notice.field('M'));
        assertEquals("", notice.field('D'));
        assertNull(notice.field('H'));
        assertEquals("NOTICE:  notice é", notice.message());
        assertEquals("NOTICE:  notice é", notice.toString());
        String[] names = {"café", "😀", "last"};
        int[] oids = {25, 1043, 25};
        int[] modifiers = {-1, 12, -1};
        String[][] values = {{null, null, ""}, {"é", "😀", "z"}};
        PqResult rows = PqFixtures.rows(names, oids, modifiers, values);
        assertRows(rows);
        names[0] = "changed";
        oids[0] = 23;
        modifiers[1] = 99;
        values[1][0] = "changed";
        values[0][2] = null;
        values[1] = new String[] {"new", "row", "values"};
        assertRows(rows);
        byte[] copiedCell = rows.bytes(1, 0);
        copiedCell[0] = 0;
        assertEquals("é", rows.string(1, 0));
        PqResult otherRows = PqFixtures.rows(new String[] {"x"}, new int[] {25},
                new int[] {-1}, new String[][] {{"other"}});
        assertNotSame(rows, otherRows);
        assertNotSame(rows.data(), otherRows.data());
        PqResult zero = PqFixtures.rows(new String[] {"café"}, new int[] {25},
                new int[] {-1}, new String[0][]);
        assertEquals(2, zero.status());
        assertEquals("SELECT 0", zero.commandStatus());
        assertEquals("0", zero.commandTuples());
        assertEquals(1, zero.columnCount());
        assertEquals("café", zero.fieldName(0));
        assertEquals(25, zero.typeOid(0));
        assertEquals(0, zero.rowCount());
        header(PqFixtures.rows(new String[0], new int[0], new int[0], new String[0][]),
                2, "SELECT 0", "0", "");
        PqResult duplicates = PqFixtures.rows(new String[] {"x", "x"}, new int[] {25, 25},
                new int[] {-1, -1}, new String[0][]);
        assertEquals(0, duplicates.fieldIndex("x"));
        assertEquals(-1, duplicates.fieldIndex("X"));
        assertThrows(IndexOutOfBoundsException.class, () -> rows.fieldName(-1));
        assertThrows(IndexOutOfBoundsException.class, () -> rows.fieldName(3));
        assertThrows(IndexOutOfBoundsException.class, () -> rows.string(-1, 0));
        assertThrows(IndexOutOfBoundsException.class, () -> rows.string(2, 0));
        assertThrows(IndexOutOfBoundsException.class, () -> rows.string(0, -1));
        assertThrows(IndexOutOfBoundsException.class, () -> rows.string(0, 3));
        assertThrows(IndexOutOfBoundsException.class, () -> zero.string(0, 0));
        assertThrows(IndexOutOfBoundsException.class, () -> rows.parameterType(0));
        PqResult command = PqFixtures.command("INSERT 0 2", "2");
        header(command, 1, "INSERT 0 2", "2", "");
        assertNull(command.sqlState());
        assertNull(command.errorField('M'));
        header(PqFixtures.command("CREATE TABLE", ""), 1, "CREATE TABLE", "", "");
        assertNotSame(command, PqFixtures.command("INSERT 0 2", "2"));
        PqResult empty = PqFixtures.empty();
        header(empty, 0, "", "", "");
        assertNull(empty.sqlState());
        assertNull(empty.errorField('M'));
        assertNotSame(empty, PqFixtures.empty());
    }

    @Test
    void consumerDiagnosticsSmoke() throws Exception {
        Map<Character, String> errors = allFields("ERROR", "23505", "duplicate key");
        Map<Character, String> notices = allFields("NOTICE", "01000", "notice é");
        PqResult result = PqFixtures.error(errors, "formatted error\n");
        PqNotice notice = PqFixtures.notice(notices, "formatted notice\n");
        String[] names = {"café", "😀", "last"};
        int[] oids = {25, 1043, 25};
        int[] modifiers = {-1, 12, -1};
        String[][] values = {{null, null, ""}, {"é", "😀", "z"}};
        PqResult rows = PqFixtures.rows(names, oids, modifiers, values);
        PqResult command = PqFixtures.command("INSERT 0 2", "2");
        PqResult empty = PqFixtures.empty();
        PSQLException head = Errors.server(result, false);
        SQLWarning warnings = Errors.warning(notice);
        fresh(head, PSQLException.class, "23505", "ERROR: duplicate key", null);
        fresh(warnings, PSQLWarning.class, "01000", "notice é", null);
        errors.replaceAll((code, value) -> "overwritten");
        notices.replaceAll((code, value) -> "overwritten");
        errors.clear();
        notices.clear();
        names[0] = "overwritten";
        oids[0] = 23;
        modifiers[1] = 99;
        values[1][0] = "overwritten";
        values[0] = new String[] {"new", "row", "values"};
        PSQLException unrelated = Errors.server(PqFixtures.error(
                Map.of('S', "ERROR", 'C', "22023", 'M', "unrelated"), "other"), true);
        SQLWarning unrelatedWarning = Errors.warning(PqFixtures.notice(
                Map.of('S', "NOTICE", 'C', "01000", 'M', "unrelated notice"), "other"));
        assertRows(rows);
        header(command, 1, "INSERT 0 2", "2", "");
        header(empty, 0, "", "", "");
        assertNull(command.sqlState());
        assertNull(empty.sqlState());
        IllegalStateException nested = new IllegalStateException("nested boundary cause");
        PqException failure = new PqException(PqException.CONNECT_FAILED,
                "connection to server at \"127.0.0.1\", port 5432 failed: FATAL:  database \"nope\""
                        + " does not exist", nested);
        SQLException connection = Errors.pq(failure);
        client(connection, PSQLException.class, "3D000", "connection to server at \"127.0.0.1\","
                + " port 5432 failed: FATAL:  database \"nope\" does not exist", failure);
        SQLException closed = Errors.closedResultSet();
        client(closed, PSQLException.class, "55000", "This ResultSet is closed.", null);
        head.setNextException(connection);
        head.setNextException(closed);
        SQLWarning next = Errors.warning(PqFixtures.notice(Map.of('S', "NOTICE", 'C', "01001",
                'M', "second notice", 'D', "second detail"), "different second formatting"));
        SQLWarning last = Errors.warning(PqFixtures.notice(Map.of('S', "NOTICE", 'C', "01002",
                'M', "third notice", 'H', "third hint"), "different third formatting"));
        fresh(next, PSQLWarning.class, "01001", "second notice", null);
        fresh(last, PSQLWarning.class, "01002", "third notice", null);
        warnings.initCause(nested);
        warnings.setNextWarning(next);
        warnings.setNextWarning(last);
        assertSame(connection, head.getNextException());
        assertSame(closed, connection.getNextException());
        assertSame(failure, connection.getCause());
        assertSame(nested, failure.getCause());
        assertSame(nested, warnings.getCause());
        assertSame(next, warnings.getNextWarning());
        assertSame(last, next.getNextWarning());
        consumerGraph(head, warnings);
        fresh(unrelated, PSQLException.class, "22023", "ERROR: unrelated", null);
        assertEquals("unrelated", unrelated.getServerErrorMessage().getMessage());
        fresh(unrelatedWarning, PSQLWarning.class, "01000", "unrelated notice", null);
        assertNull(unrelatedWarning.getNextWarning());
        assertEquals("unrelated notice",
                ((PSQLWarning) unrelatedWarning).getServerErrorMessage().getMessage());
        primaryFactories();
        mapped(PqException.UNSUPPORTED, "the loaded library does not provide PQclosePrepared",
                "0A000", SQLFeatureNotSupportedException.class);
        Object[] restored = roundTrip(head, warnings);
        SQLException copiedError = (SQLException) restored[0];
        SQLWarning copiedWarning = (SQLWarning) restored[1];
        consumerGraph(copiedError, copiedWarning);
        assertSame(copiedError.getNextException().getCause().getCause(), copiedWarning.getCause());
    }

    private static void primaryFactories() {
        client(Errors.closedConnection(), PSQLException.class, "08003",
                "This connection has been closed.", null);
        client(Errors.closedStatement(), PSQLException.class, "55000",
                "This statement has been closed.", null);
        client(Errors.closedResultSet(), PSQLException.class, "55000",
                "This ResultSet is closed.", null);
        // pgjdbc 42.7.13 Driver.notImplemented(String.class, "getThing(int)"), JDK 17.0.13.
        client(Errors.notImplemented(String.class, "getThing(int)"),
                SQLFeatureNotSupportedException.class, "0A000",
                "Method java.lang.String.getThing(int) is not yet implemented.", null);
        client(Errors.columnIndex(0, 2), PSQLException.class, "22023",
                "The column index is out of range: 0, number of columns: 2.", null);
        client(Errors.parameterIndex(3, 2), PSQLException.class, "22023",
                "The parameter index is out of range: 3, number of parameters: 2.", null);
        client(Errors.invalidValue("maxRows", -1), PSQLException.class, "22023",
                "Invalid value for maxRows: -1.", null);
        // pgjdbc 42.7.13 new PGSimpleDataSource().unwrap(Runnable.class), no connection.
        client(Errors.cannotUnwrap(Runnable.class), SQLException.class, null,
                "Cannot unwrap to java.lang.Runnable", null);
    }

    private static void mapped(int kind, String message, String state, Class<?> type) {
        IllegalStateException nested = new IllegalStateException("nested boundary cause");
        PqException input = new PqException(kind, message, nested);
        client(Errors.pq(input), type, state, message, input);
        assertSame(nested, input.getCause());
        assertEquals("nested boundary cause", input.getCause().getMessage());
    }

    private static void clientShape(SQLException error, Class<?> type, String state, String text) {
        assertEquals(type, error.getClass());
        assertEquals(state, error.getSQLState());
        assertEquals(text, error.getMessage());
        assertEquals(0, error.getErrorCode());
    }

    private static void fresh(SQLException error, Class<?> type, String state, String text,
            Throwable cause) {
        clientShape(error, type, state, text);
        assertSame(cause, error.getCause());
        assertNull(error.getNextException());
    }

    private static void client(SQLException error, Class<?> type, String state, String text,
            Throwable cause) {
        fresh(error, type, state, text, cause);
        if (error instanceof PSQLException pq) {
            assertNull(pq.getServerErrorMessage());
        }
    }

    private static Map<Character, String> allFields(String severity, String state, String primary) {
        Map<Character, String> fields = new HashMap<>(Map.of('S', severity, 'V', severity,
                'C', state, 'M', primary, 'D', "detail é", 'H', "retry", 'P', "7", 'p', "9",
                'q', "SELECT internal", 'W', "during insert"));
        fields.putAll(Map.of('s', "app", 't', "items", 'c', "id", 'd', "int4", 'n', "items_pkey",
                'F', "source.c", 'L', "42", 'R', "check_unique"));
        return fields;
    }

    private static void snapshot(ServerErrorMessage error, String severity, String state,
            String primary) {
        assertEquals(severity, error.getSeverity());
        assertEquals(state, error.getSQLState());
        assertEquals(primary, error.getMessage());
        assertEquals("detail é", error.getDetail());
        assertEquals("retry", error.getHint());
        assertEquals(7, error.getPosition());
        assertEquals(9, error.getInternalPosition());
        assertEquals("SELECT internal", error.getInternalQuery());
        assertEquals("during insert", error.getWhere());
        assertEquals("app", error.getSchema());
        assertEquals("items", error.getTable());
        assertEquals("id", error.getColumn());
        assertEquals("int4", error.getDatatype());
        assertEquals("items_pkey", error.getConstraint());
        assertEquals("source.c", error.getFile());
        assertEquals(42, error.getLine());
        assertEquals("check_unique", error.getRoutine());
    }

    private static void absentOptionals(ServerErrorMessage error) {
        assertNull(error.getHint());
        assertEquals(0, error.getPosition());
        assertEquals(0, error.getInternalPosition());
        assertNull(error.getInternalQuery());
        assertNull(error.getWhere());
        assertNull(error.getSchema());
        assertNull(error.getTable());
        assertNull(error.getColumn());
        assertNull(error.getDatatype());
        assertNull(error.getConstraint());
        assertNull(error.getFile());
        assertEquals(0, error.getLine());
        assertNull(error.getRoutine());
    }

    private static void header(PqResult result, int status, String tag, String tuples, String text) {
        assertEquals(status, result.status());
        assertEquals(tag, result.commandStatus());
        assertEquals(tuples, result.commandTuples());
        assertEquals(0L, result.oidValue());
        assertEquals(0, result.columnCount());
        assertEquals(0, result.rowCount());
        assertEquals(0, result.parameterCount());
        assertEquals(text, result.errorMessage());
    }

    private static void assertRows(PqResult rows) {
        assertEquals(2, rows.status());
        assertEquals("SELECT 2", rows.commandStatus());
        assertEquals("2", rows.commandTuples());
        assertEquals(3, rows.columnCount());
        assertEquals(2, rows.rowCount());
        assertEquals(0L, rows.oidValue());
        assertEquals(0, rows.parameterCount());
        assertEquals("", rows.errorMessage());
        assertNull(rows.sqlState());
        assertNull(rows.errorField('M'));
        assertEquals("café", rows.fieldName(0));
        assertEquals("😀", rows.fieldName(1));
        assertEquals("last", rows.fieldName(2));
        assertEquals(0, rows.fieldIndex("café"));
        assertEquals(1, rows.fieldIndex("😀"));
        assertEquals(2, rows.fieldIndex("last"));
        assertEquals(-1, rows.fieldIndex("missing"));
        assertEquals(25, rows.typeOid(0));
        assertEquals(1043, rows.typeOid(1));
        assertEquals(25, rows.typeOid(2));
        assertEquals(-1, rows.typeModifier(0));
        assertEquals(12, rows.typeModifier(1));
        assertEquals(-1, rows.typeModifier(2));
        for (int column = 0; column < 3; column++) {
            assertEquals(0, rows.tableOid(column));
            assertEquals(0, rows.tableColumn(column));
            assertEquals(-1, rows.typeSize(column));
            assertEquals(0, rows.format(column));
            assertEquals(0, rows.offset(0, column));
            assertEquals(0, rows.length(0, column));
            assertFalse(rows.isNull(1, column));
        }
        for (int column = 0; column < 2; column++) {
            assertTrue(rows.isNull(0, column));
            assertNull(rows.string(0, column));
            assertNull(rows.bytes(0, column));
        }
        assertFalse(rows.isNull(0, 2));
        assertEquals("", rows.string(0, 2));
        assertArrayEquals(new byte[0], rows.bytes(0, 2));
        assertEquals("é", rows.string(1, 0));
        assertEquals("😀", rows.string(1, 1));
        assertEquals("z", rows.string(1, 2));
        assertEquals(0, rows.offset(1, 0));
        assertEquals(2, rows.offset(1, 1));
        assertEquals(6, rows.offset(1, 2));
        assertEquals(2, rows.length(1, 0));
        assertEquals(4, rows.length(1, 1));
        assertEquals(1, rows.length(1, 2));
        assertArrayEquals(new byte[] {(byte) 0xc3, (byte) 0xa9, (byte) 0xf0,
            (byte) 0x9f, (byte) 0x98, (byte) 0x80, 0x7a}, rows.data());
    }

    private static void consumerGraph(SQLException error, SQLWarning warning) {
        clientShape(error, PSQLException.class, "23505", "ERROR: duplicate key");
        assertNull(error.getCause());
        snapshot(((PSQLException) error).getServerErrorMessage(), "ERROR", "23505", "duplicate key");
        SQLException next = error.getNextException();
        clientShape(next, PSQLException.class, "3D000", "connection to server at \"127.0.0.1\","
                + " port 5432 failed: FATAL:  database \"nope\" does not exist");
        assertNull(((PSQLException) next).getServerErrorMessage());
        PqException cause = assertInstanceOf(PqException.class, next.getCause());
        assertEquals(9, cause.kind());
        assertEquals("connection to server at \"127.0.0.1\", port 5432 failed: FATAL:  database"
                + " \"nope\" does not exist", cause.getMessage());
        assertInstanceOf(IllegalStateException.class, cause.getCause());
        assertEquals("nested boundary cause", cause.getCause().getMessage());
        client(next.getNextException(), PSQLException.class, "55000",
                "This ResultSet is closed.", null);
        clientShape(warning, PSQLWarning.class, "01000", "notice é");
        snapshot(((PSQLWarning) warning).getServerErrorMessage(), "NOTICE", "01000", "notice é");
        assertInstanceOf(IllegalStateException.class, warning.getCause());
        assertEquals("nested boundary cause", warning.getCause().getMessage());
        SQLWarning second = warning.getNextWarning();
        clientShape(second, PSQLWarning.class, "01001", "second notice");
        assertNull(second.getCause());
        assertEquals("second detail", ((PSQLWarning) second).getServerErrorMessage().getDetail());
        assertEquals("NOTICE", ((PSQLWarning) second).getServerErrorMessage().getSeverity());
        SQLWarning third = second.getNextWarning();
        fresh(third, PSQLWarning.class, "01002", "third notice", null);
        assertEquals("third hint", ((PSQLWarning) third).getServerErrorMessage().getHint());
        assertEquals("NOTICE", ((PSQLWarning) third).getServerErrorMessage().getSeverity());
        assertNull(third.getNextWarning());
    }

    private static Object[] roundTrip(SQLException error, SQLWarning warning) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(new Object[] {error, warning});
        }
        try (ObjectInputStream in = new ObjectInputStream(
                new ByteArrayInputStream(bytes.toByteArray()))) {
            return (Object[]) in.readObject();
        }
    }
}
