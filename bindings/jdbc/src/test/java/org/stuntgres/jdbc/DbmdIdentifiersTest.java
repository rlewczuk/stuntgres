package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertAll;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.HashMap;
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
class DbmdIdentifiersTest {
    private static final Set<String> IDENTIFIERS = Set.of(
            "supportsMixedCaseIdentifiers()", "storesUpperCaseIdentifiers()",
            "storesLowerCaseIdentifiers()", "storesMixedCaseIdentifiers()",
            "supportsMixedCaseQuotedIdentifiers()", "storesUpperCaseQuotedIdentifiers()",
            "storesLowerCaseQuotedIdentifiers()", "storesMixedCaseQuotedIdentifiers()",
            "getIdentifierQuoteString()", "getSearchStringEscape()", "getExtraNameCharacters()",
            "getSchemaTerm()", "getProcedureTerm()", "getCatalogTerm()", "isCatalogAtStart()",
            "getCatalogSeparator()", "supportsSchemasInDataManipulation()",
            "supportsSchemasInProcedureCalls()", "supportsSchemasInTableDefinitions()",
            "supportsSchemasInIndexDefinitions()", "supportsSchemasInPrivilegeDefinitions()",
            "supportsCatalogsInDataManipulation()", "supportsCatalogsInProcedureCalls()",
            "supportsCatalogsInTableDefinitions()", "supportsCatalogsInIndexDefinitions()",
            "supportsCatalogsInPrivilegeDefinitions()", "getSQLStateType()");

    private static final List<Answer> ANSWERS = List.of(
            new Answer("supportsMixedCaseIdentifiers", false),
            new Answer("storesUpperCaseIdentifiers", false),
            new Answer("storesLowerCaseIdentifiers", true),
            new Answer("storesMixedCaseIdentifiers", false),
            new Answer("supportsMixedCaseQuotedIdentifiers", true),
            new Answer("storesUpperCaseQuotedIdentifiers", false),
            new Answer("storesLowerCaseQuotedIdentifiers", false),
            new Answer("storesMixedCaseQuotedIdentifiers", false),
            new Answer("getIdentifierQuoteString", "\""),
            new Answer("getSearchStringEscape", "\\"),
            new Answer("getExtraNameCharacters", ""),
            new Answer("getSchemaTerm", "schema"),
            new Answer("getProcedureTerm", "function"),
            new Answer("getCatalogTerm", "database"),
            new Answer("isCatalogAtStart", true),
            new Answer("getCatalogSeparator", "."),
            new Answer("supportsSchemasInDataManipulation", true),
            new Answer("supportsSchemasInProcedureCalls", true),
            new Answer("supportsSchemasInTableDefinitions", true),
            new Answer("supportsSchemasInIndexDefinitions", true),
            new Answer("supportsSchemasInPrivilegeDefinitions", true),
            new Answer("supportsCatalogsInDataManipulation", false),
            new Answer("supportsCatalogsInProcedureCalls", false),
            new Answer("supportsCatalogsInTableDefinitions", false),
            new Answer("supportsCatalogsInIndexDefinitions", false),
            new Answer("supportsCatalogsInPrivilegeDefinitions", false),
            new Answer("getSQLStateType", 2));

    @Test
    void everyMethod(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData metadata = connection.getMetaData();
            assertAll("identifier metadata answers",
                    ANSWERS.stream().map(answer -> () -> assertAnswer(metadata, answer)));
        }
    }

    @Test
    void complete() throws NoSuchMethodException {
        Map<String, Class<?>> expected = new HashMap<>();
        for (Answer answer : ANSWERS) {
            assertNull(expected.put(answer.name(), answer.method().getReturnType()), answer.name());
        }
        assertEquals(27, expected.size(), "distinct JDBC signatures");

        Map<String, Class<?>> declared = new HashMap<>();
        for (Method method : PgDatabaseMetaData.class.getDeclaredMethods()) {
            if (Modifier.isPublic(method.getModifiers())
                    && IDENTIFIERS.contains(signature(method))) {
                assertFalse(Modifier.isStatic(method.getModifiers()), method::toString);
                assertEquals(0, method.getParameterCount(), method::toString);
                assertNull(declared.put(method.getName(), method.getReturnType()), method::toString);
            }
        }
        assertEquals(expected, declared, "public identifier declarations");
    }

    @Test
    void closedConstant(TestDatabase db) throws SQLException {
        DatabaseMetaData metadata = closedMetadata(db);
        String call = "getIdentifierQuoteString() after close";
        try {
            assertEquals("\"", metadata.getIdentifierQuoteString(), call);
        } catch (SQLException failure) {
            throw callFailure(call, failure);
        }
    }

    @Test
    @Modes({Mode.REFERENCE})
    void closedComputedReference(TestDatabase db) throws SQLException {
        DatabaseMetaData metadata = closedMetadata(db);
        assertSqlState("08003", metadata::isReadOnly);
    }

    private static DatabaseMetaData closedMetadata(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            return connection.getMetaData();
        }
    }

    private static void assertAnswer(DatabaseMetaData metadata, Answer answer)
            throws ReflectiveOperationException {
        String call = answer.name() + "()";
        try {
            assertEquals(answer.expected(), answer.method().invoke(metadata), call);
        } catch (InvocationTargetException failure) {
            throw callFailure(call, failure.getCause());
        }
    }

    private static AssertionError callFailure(String call, Throwable cause) {
        String state = cause instanceof SQLException sql ? " (SQLState " + sql.getSQLState() + ")"
                : "";
        return new AssertionError(call + state, cause);
    }

    private record Answer(String name, Object expected) {
        private Method method() throws NoSuchMethodException {
            return DatabaseMetaData.class.getMethod(name);
        }
    }

    private static String signature(Method method) {
        return method.getName() + Arrays.stream(method.getParameterTypes())
                .map(Class::getTypeName).collect(Collectors.joining(", ", "(", ")"));
    }
}
