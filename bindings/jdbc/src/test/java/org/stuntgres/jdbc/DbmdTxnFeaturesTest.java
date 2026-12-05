package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class DbmdTxnFeaturesTest {
    private static final Set<String> TXN_FEATURES = Set.of(
            "allProceduresAreCallable()", "allTablesAreSelectable()", "usesLocalFiles()",
            "usesLocalFilePerTable()", "supportsMultipleResultSets()",
            "supportsMultipleTransactions()", "supportsPositionedDelete()",
            "supportsPositionedUpdate()", "supportsSelectForUpdate()", "supportsStoredProcedures()",
            "supportsOpenCursorsAcrossCommit()", "supportsOpenCursorsAcrossRollback()",
            "supportsOpenStatementsAcrossCommit()", "supportsOpenStatementsAcrossRollback()",
            "supportsTransactions()", "supportsTransactionIsolationLevel(int)",
            "supportsDataDefinitionAndDataManipulationTransactions()",
            "supportsDataManipulationTransactionsOnly()", "dataDefinitionCausesTransactionCommit()",
            "dataDefinitionIgnoredInTransactions()", "supportsResultSetType(int)",
            "supportsResultSetConcurrency(int, int)", "ownUpdatesAreVisible(int)",
            "ownDeletesAreVisible(int)", "ownInsertsAreVisible(int)",
            "othersUpdatesAreVisible(int)", "othersDeletesAreVisible(int)",
            "othersInsertsAreVisible(int)", "updatesAreDetected(int)", "deletesAreDetected(int)",
            "insertsAreDetected(int)", "supportsBatchUpdates()", "supportsSavepoints()",
            "supportsNamedParameters()", "supportsMultipleOpenResults()",
            "supportsGetGeneratedKeys()", "supportsResultSetHoldability(int)",
            "getResultSetHoldability()", "locatorsUpdateCopy()", "supportsStatementPooling()",
            "supportsStoredFunctionsUsingCallSyntax()", "autoCommitFailureClosesAllResultSets()",
            "generatedKeyAlwaysReturned()", "supportsRefCursors()");

    private static final int[] RESULT_SET_TYPES = {
        ResultSet.TYPE_FORWARD_ONLY, ResultSet.TYPE_SCROLL_INSENSITIVE,
        ResultSet.TYPE_SCROLL_SENSITIVE, -1
    };

    @Test
    void everyNoArgMethod(TestDatabase db) throws SQLException, NoSuchMethodException {
        assertAnswers(db, noArgAnswers());
    }

    @Test
    void isolationLevels(TestDatabase db) throws SQLException, NoSuchMethodException {
        assertAnswers(db, isolationAnswers());
    }

    @Test
    void resultSetTypes(TestDatabase db) throws SQLException, NoSuchMethodException {
        assertAnswers(db, resultSetAnswers());
    }

    @Test
    void visibility(TestDatabase db) throws SQLException, NoSuchMethodException {
        assertAnswers(db, visibilityAnswers());
    }

    @Test
    void refCursors(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            try {
                assertTrue(metadata.supportsRefCursors());
            } catch (SQLException failure) {
                throw callFailure("supportsRefCursors()", failure);
            }
        }
    }

    @Test
    void closedConstant(TestDatabase db) throws SQLException {
        DatabaseMetaData metadata;
        try (Connection connection = db.connect()) {
            metadata = connection.getMetaData();
        }
        try {
            assertTrue(metadata.supportsTransactions());
        } catch (SQLException failure) {
            throw callFailure("supportsTransactions() on closed metadata", failure);
        }
    }

    @Test
    @Modes({Mode.REFERENCE})
    void closedComputedReference(TestDatabase db) throws SQLException {
        DatabaseMetaData metadata;
        try (Connection connection = db.connect()) {
            metadata = connection.getMetaData();
        }
        assertSqlState("08003", metadata::isReadOnly);
    }

    @Test
    void complete(TestDatabase db) throws SQLException, ReflectiveOperationException {
        List<Method> declared = Arrays.stream(PgDatabaseMetaData.class.getDeclaredMethods())
                .filter(method -> Modifier.isPublic(method.getModifiers()))
                .filter(method -> TXN_FEATURES.contains(signature(method)))
                .toList();
        assertEquals(44, declared.size(), "transaction answers declared by PgDatabaseMetaData");
        Set<Method> expected = new HashSet<>();
        for (Method method : declared) {
            expected.add(DatabaseMetaData.class.getMethod(
                    method.getName(), method.getParameterTypes()));
        }

        Map<Method, Answer> representatives = new LinkedHashMap<>();
        for (List<Answer> table : List.of(
                noArgAnswers(), isolationAnswers(), resultSetAnswers(), visibilityAnswers())) {
            for (Answer answer : table) {
                representatives.putIfAbsent(answer.method(), answer);
            }
        }

        Set<Method> exercised = new HashSet<>();
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            for (Answer answer : representatives.values()) {
                assertAnswer(metadata, answer);
                exercised.add(answer.method());
            }
        }
        assertEquals(expected, exercised, "declared versus exercised JDBC signatures");
        assertEquals(44, exercised.size(), "exercised JDBC signatures");
        long noArgs = exercised.stream().filter(method -> method.getParameterCount() == 0).count();
        assertEquals(31, noArgs, "no-argument signatures");
        assertEquals(13, exercised.size() - noArgs, "argument-taking signatures");
    }

    private static List<Answer> noArgAnswers() throws NoSuchMethodException {
        String[] supported = {
            "allProceduresAreCallable", "allTablesAreSelectable",
            "supportsMultipleResultSets", "supportsMultipleTransactions",
            "supportsSelectForUpdate", "supportsStoredProcedures",
            "supportsOpenStatementsAcrossCommit", "supportsOpenStatementsAcrossRollback",
            "supportsTransactions", "supportsDataDefinitionAndDataManipulationTransactions",
            "supportsBatchUpdates", "supportsRefCursors", "supportsStoredFunctionsUsingCallSyntax",
            "generatedKeyAlwaysReturned", "supportsSavepoints", "supportsGetGeneratedKeys",
            "locatorsUpdateCopy"
        };
        String[] unsupported = {
            "usesLocalFiles", "usesLocalFilePerTable", "supportsPositionedDelete",
            "supportsPositionedUpdate", "supportsOpenCursorsAcrossCommit",
            "supportsOpenCursorsAcrossRollback", "supportsDataManipulationTransactionsOnly",
            "dataDefinitionCausesTransactionCommit", "dataDefinitionIgnoredInTransactions",
            "autoCommitFailureClosesAllResultSets", "supportsNamedParameters",
            "supportsMultipleOpenResults", "supportsStatementPooling"
        };
        List<Answer> answers = new ArrayList<>();
        for (String name : supported) {
            answers.add(new Answer(DatabaseMetaData.class.getMethod(name), true));
        }
        for (String name : unsupported) {
            answers.add(new Answer(DatabaseMetaData.class.getMethod(name), false));
        }
        answers.add(new Answer(DatabaseMetaData.class.getMethod("getResultSetHoldability"), 1));
        return answers;
    }

    private static List<Answer> isolationAnswers() throws NoSuchMethodException {
        int[] levels = {
            Connection.TRANSACTION_NONE, Connection.TRANSACTION_READ_UNCOMMITTED,
            Connection.TRANSACTION_READ_COMMITTED, Connection.TRANSACTION_REPEATABLE_READ,
            Connection.TRANSACTION_SERIALIZABLE, -1
        };
        boolean[] supported = {false, true, true, true, true, false};
        Method method = DatabaseMetaData.class.getMethod(
                "supportsTransactionIsolationLevel", int.class);
        List<Answer> answers = new ArrayList<>();
        for (int i = 0; i < levels.length; i++) {
            answers.add(new Answer(method, supported[i], levels[i]));
        }
        return answers;
    }

    private static List<Answer> resultSetAnswers() throws NoSuchMethodException {
        int[] concurrencies = {ResultSet.CONCUR_READ_ONLY, ResultSet.CONCUR_UPDATABLE, -1};
        boolean[] supportedTypes = {true, true, false, true};
        boolean[][] supportedConcurrency = {
            {true, true, true},
            {true, true, true},
            {false, false, false},
            {true, true, true}
        };
        int[] holdabilities = {ResultSet.HOLD_CURSORS_OVER_COMMIT, ResultSet.CLOSE_CURSORS_AT_COMMIT,
            -1};
        Method typeSupport = DatabaseMetaData.class.getMethod("supportsResultSetType", int.class);
        Method concurrencySupport = DatabaseMetaData.class.getMethod(
                "supportsResultSetConcurrency", int.class, int.class);
        Method holdabilitySupport = DatabaseMetaData.class.getMethod(
                "supportsResultSetHoldability", int.class);
        List<Answer> answers = new ArrayList<>();
        for (int i = 0; i < RESULT_SET_TYPES.length; i++) {
            int type = RESULT_SET_TYPES[i];
            answers.add(new Answer(typeSupport, supportedTypes[i], type));
            for (int j = 0; j < concurrencies.length; j++) {
                answers.add(new Answer(concurrencySupport, supportedConcurrency[i][j],
                        type, concurrencies[j]));
            }
        }
        for (int holdability : holdabilities) {
            answers.add(new Answer(holdabilitySupport, true, holdability));
        }
        return answers;
    }

    private static List<Answer> visibilityAnswers() throws NoSuchMethodException {
        String[] visible = {"ownUpdatesAreVisible", "ownDeletesAreVisible", "ownInsertsAreVisible"};
        String[] notVisibleOrDetected = {
            "othersUpdatesAreVisible", "othersDeletesAreVisible", "othersInsertsAreVisible",
            "updatesAreDetected", "deletesAreDetected", "insertsAreDetected"
        };
        List<Answer> answers = new ArrayList<>();
        addVisibilityAnswers(answers, visible, true);
        addVisibilityAnswers(answers, notVisibleOrDetected, false);
        return answers;
    }

    private static void addVisibilityAnswers(List<Answer> answers, String[] names, boolean expected)
            throws NoSuchMethodException {
        for (String name : names) {
            Method method = DatabaseMetaData.class.getMethod(name, int.class);
            for (int type : RESULT_SET_TYPES) {
                answers.add(new Answer(method, expected, type));
            }
        }
    }

    private static void assertAnswers(TestDatabase db, List<Answer> answers) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll(answers.stream().map(answer -> () -> assertAnswer(metadata, answer)));
        }
    }

    private static void assertAnswer(DatabaseMetaData metadata, Answer answer)
            throws IllegalAccessException {
        String call = answer.method().getName() + Arrays.toString(answer.arguments());
        try {
            Object actual = answer.method().invoke(metadata, answer.arguments());
            assertEquals(answer.expected(), actual, call);
        } catch (InvocationTargetException failure) {
            throw callFailure(call, failure.getCause());
        }
    }

    private static AssertionError callFailure(String call, Throwable cause) {
        String detail = cause instanceof SQLException sql ? " (SQLState " + sql.getSQLState() + ")"
                : "";
        return new AssertionError(call + detail, cause);
    }

    private record Answer(Method method, Object expected, Object... arguments) {
    }

    private static String signature(Method method) {
        return method.getName() + Arrays.stream(method.getParameterTypes())
                .map(Class::getTypeName).collect(Collectors.joining(", ", "(", ")"));
    }
}
