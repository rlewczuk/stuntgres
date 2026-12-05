package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Set;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
class DbmdSqlFeaturesTest {
    private static final Set<String> SQL_FEATURES = Set.of(
            "nullsAreSortedHigh()", "nullsAreSortedLow()", "nullsAreSortedAtStart()",
            "nullsAreSortedAtEnd()", "supportsAlterTableWithAddColumn()",
            "supportsAlterTableWithDropColumn()", "supportsColumnAliasing()",
            "nullPlusNonNullIsNull()", "supportsConvert()", "supportsConvert(int, int)",
            "supportsTableCorrelationNames()", "supportsDifferentTableCorrelationNames()",
            "supportsExpressionsInOrderBy()", "supportsOrderByUnrelated()", "supportsGroupBy()",
            "supportsGroupByUnrelated()", "supportsGroupByBeyondSelect()",
            "supportsLikeEscapeClause()", "supportsNonNullableColumns()",
            "supportsMinimumSQLGrammar()", "supportsCoreSQLGrammar()",
            "supportsExtendedSQLGrammar()", "supportsANSI92EntryLevelSQL()",
            "supportsANSI92IntermediateSQL()", "supportsANSI92FullSQL()",
            "supportsIntegrityEnhancementFacility()",
            "supportsOuterJoins()", "supportsFullOuterJoins()", "supportsLimitedOuterJoins()",
            "supportsSubqueriesInComparisons()", "supportsSubqueriesInExists()",
            "supportsSubqueriesInIns()", "supportsSubqueriesInQuantifieds()",
            "supportsCorrelatedSubqueries()", "supportsUnion()", "supportsUnionAll()");

    @Test
    void everyMethod(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            DatabaseMetaData md = connection.getMetaData();
            assertTrue(md.nullsAreSortedHigh(), "nullsAreSortedHigh");
            assertFalse(md.nullsAreSortedLow(), "nullsAreSortedLow");
            assertFalse(md.nullsAreSortedAtStart(), "nullsAreSortedAtStart");
            assertFalse(md.nullsAreSortedAtEnd(), "nullsAreSortedAtEnd");
            assertTrue(md.supportsAlterTableWithAddColumn(), "supportsAlterTableWithAddColumn");
            assertTrue(md.supportsAlterTableWithDropColumn(), "supportsAlterTableWithDropColumn");
            assertTrue(md.supportsColumnAliasing(), "supportsColumnAliasing");
            assertTrue(md.nullPlusNonNullIsNull(), "nullPlusNonNullIsNull");
            assertFalse(md.supportsConvert(), "supportsConvert()");
            assertTrue(md.supportsTableCorrelationNames(), "supportsTableCorrelationNames");
            assertFalse(md.supportsDifferentTableCorrelationNames(),
                    "supportsDifferentTableCorrelationNames");
            assertTrue(md.supportsExpressionsInOrderBy(), "supportsExpressionsInOrderBy");
            assertTrue(md.supportsOrderByUnrelated(), "supportsOrderByUnrelated");
            assertTrue(md.supportsGroupBy(), "supportsGroupBy");
            assertTrue(md.supportsGroupByUnrelated(), "supportsGroupByUnrelated");
            assertTrue(md.supportsGroupByBeyondSelect(), "supportsGroupByBeyondSelect");
            assertTrue(md.supportsLikeEscapeClause(), "supportsLikeEscapeClause");
            assertTrue(md.supportsNonNullableColumns(), "supportsNonNullableColumns");
            assertTrue(md.supportsMinimumSQLGrammar(), "supportsMinimumSQLGrammar");
            assertFalse(md.supportsCoreSQLGrammar(), "supportsCoreSQLGrammar");
            assertFalse(md.supportsExtendedSQLGrammar(), "supportsExtendedSQLGrammar");
            assertTrue(md.supportsANSI92EntryLevelSQL(), "supportsANSI92EntryLevelSQL");
            assertFalse(md.supportsANSI92IntermediateSQL(), "supportsANSI92IntermediateSQL");
            assertFalse(md.supportsANSI92FullSQL(), "supportsANSI92FullSQL");
            assertTrue(md.supportsIntegrityEnhancementFacility(),
                    "supportsIntegrityEnhancementFacility");
            assertTrue(md.supportsOuterJoins(), "supportsOuterJoins");
            assertTrue(md.supportsFullOuterJoins(), "supportsFullOuterJoins");
            assertTrue(md.supportsLimitedOuterJoins(), "supportsLimitedOuterJoins");
            assertTrue(md.supportsSubqueriesInComparisons(), "supportsSubqueriesInComparisons");
            assertTrue(md.supportsSubqueriesInExists(), "supportsSubqueriesInExists");
            assertTrue(md.supportsSubqueriesInIns(), "supportsSubqueriesInIns");
            assertTrue(md.supportsSubqueriesInQuantifieds(), "supportsSubqueriesInQuantifieds");
            assertTrue(md.supportsCorrelatedSubqueries(), "supportsCorrelatedSubqueries");
            assertTrue(md.supportsUnion(), "supportsUnion");
            assertTrue(md.supportsUnionAll(), "supportsUnionAll");
        }
    }

    @Test
    void supportsConvertPairs(TestDatabase db) throws SQLException, IllegalAccessException {
        List<Integer> types = new ArrayList<>();
        for (Field field : Types.class.getFields()) {
            int modifiers = field.getModifiers();
            if (field.getType() == int.class && Modifier.isStatic(modifiers)
                    && Modifier.isFinal(modifiers)) {
                types.add(field.getInt(null));
            }
        }
        try (Connection connection = db.connect()) {
            DatabaseMetaData md = connection.getMetaData();
            assertFalse(md.supportsConvert(Types.INTEGER, Types.VARCHAR), "INTEGER to VARCHAR");
            assertFalse(md.supportsConvert(Types.VARCHAR, Types.INTEGER), "VARCHAR to INTEGER");
            assertFalse(md.supportsConvert(Types.DATE, Types.TIMESTAMP), "DATE to TIMESTAMP");
            assertFalse(md.supportsConvert(Types.LONGVARCHAR, Types.LONGVARCHAR),
                    "LONGVARCHAR (-1) to LONGVARCHAR (-1)");
            assertFalse(md.supportsConvert(Integer.MIN_VALUE, Integer.MIN_VALUE),
                    "undefined JDBC type code in both positions");
            for (int from : types) {
                for (int to : types) {
                    assertFalse(md.supportsConvert(from, to), () -> from + " to " + to);
                }
            }
        }
    }

    @Test
    void closedConstant(TestDatabase db) throws SQLException {
        DatabaseMetaData md;
        try (Connection connection = db.connect()) {
            md = connection.getMetaData();
        }
        assertTrue(md.nullsAreSortedHigh());
    }

    @Test
    void complete() {
        Set<String> expected = Set.of(
                "nullsAreSortedHigh()", "nullsAreSortedLow()", "nullsAreSortedAtStart()",
                "nullsAreSortedAtEnd()", "supportsAlterTableWithAddColumn()",
                "supportsAlterTableWithDropColumn()", "supportsColumnAliasing()",
                "nullPlusNonNullIsNull()", "supportsConvert()", "supportsConvert(int, int)",
                "supportsTableCorrelationNames()", "supportsDifferentTableCorrelationNames()",
                "supportsExpressionsInOrderBy()", "supportsOrderByUnrelated()", "supportsGroupBy()",
                "supportsGroupByUnrelated()", "supportsGroupByBeyondSelect()",
                "supportsLikeEscapeClause()", "supportsNonNullableColumns()",
                "supportsMinimumSQLGrammar()", "supportsCoreSQLGrammar()",
                "supportsExtendedSQLGrammar()", "supportsANSI92EntryLevelSQL()",
                "supportsANSI92IntermediateSQL()", "supportsANSI92FullSQL()",
                "supportsIntegrityEnhancementFacility()", "supportsOuterJoins()",
                "supportsFullOuterJoins()", "supportsLimitedOuterJoins()",
                "supportsSubqueriesInComparisons()", "supportsSubqueriesInExists()",
                "supportsSubqueriesInIns()", "supportsSubqueriesInQuantifieds()",
                "supportsCorrelatedSubqueries()", "supportsUnion()", "supportsUnionAll()");
        Set<String> declared = Arrays.stream(PgDatabaseMetaData.class.getDeclaredMethods())
                .filter(method -> Modifier.isPublic(method.getModifiers()))
                .map(DbmdSqlFeaturesTest::signature)
                .filter(SQL_FEATURES::contains)
                .collect(Collectors.toSet());
        assertEquals(expected, declared);
    }

    private static String signature(Method method) {
        return method.getName() + Arrays.stream(method.getParameterTypes())
                .map(Class::getTypeName).collect(Collectors.joining(", ", "(", ")"));
    }
}
