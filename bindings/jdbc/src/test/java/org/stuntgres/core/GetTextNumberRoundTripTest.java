package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.InputStream;
import java.io.Reader;
import java.math.BigDecimal;
import java.math.BigInteger;
import java.sql.Connection;
import java.sql.SQLException;
import java.util.Arrays;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class GetTextNumberRoundTripTest {
    private static final String STRING = "get-string.tsv";
    private static final String BYTES = "get-bytes.tsv";
    private static final String INTEGER = "get-integer.tsv";
    private static final String DECIMAL = "get-decimal.tsv";

    // CORE §2 rejects these two getters rather than implementing them.
    private static final Set<String> STRING_EXCLUSIONS = Set.of("getNString", "getNCharacterStream");

    // The released matrix covers the legacy JDBC getUnicodeStream overload too.
    @Deprecated
    private static final Map<String, RoundTrip.RowGetter> STRING_GETTERS = Map.of(
            "getString", rs -> rs.getString(1),
            "getAsciiStream", rs -> rs.getAsciiStream(1),
            "getUnicodeStream", rs -> rs.getUnicodeStream(1),
            "getCharacterStream", rs -> rs.getCharacterStream(1),
            "getObject(String)", rs -> rs.getObject(1, String.class));

    private static final Map<String, RoundTrip.RowGetter> BYTES_GETTERS = Map.of(
            "getBytes", rs -> rs.getBytes(1),
            "getBinaryStream", rs -> rs.getBinaryStream(1),
            "getObject(byte[])", rs -> rs.getObject(1, byte[].class),
            "getObject(InputStream)", rs -> rs.getObject(1, InputStream.class),
            "getObject(Reader)", rs -> rs.getObject(1, Reader.class));

    private static final Map<String, RoundTrip.RowGetter> INTEGER_GETTERS = Map.ofEntries(
            Map.entry("getBoolean", rs -> rs.getBoolean(1)),
            Map.entry("getByte", rs -> rs.getByte(1)),
            Map.entry("getShort", rs -> rs.getShort(1)),
            Map.entry("getInt", rs -> rs.getInt(1)),
            Map.entry("getLong", rs -> rs.getLong(1)),
            Map.entry("getObject(Boolean)", rs -> rs.getObject(1, Boolean.class)),
            Map.entry("getObject(Byte)", rs -> rs.getObject(1, Byte.class)),
            Map.entry("getObject(Short)", rs -> rs.getObject(1, Short.class)),
            Map.entry("getObject(Integer)", rs -> rs.getObject(1, Integer.class)),
            Map.entry("getObject(Long)", rs -> rs.getObject(1, Long.class)),
            Map.entry("getObject(BigInteger)", rs -> rs.getObject(1, BigInteger.class)));

    // The released matrix also covers the legacy JDBC scaled getBigDecimal overload.
    @Deprecated
    private static final Map<String, RoundTrip.RowGetter> DECIMAL_GETTERS = Map.of(
            "getFloat", rs -> rs.getFloat(1),
            "getDouble", rs -> rs.getDouble(1),
            "getBigDecimal", rs -> rs.getBigDecimal(1),
            "getBigDecimal(scale=2)", rs -> rs.getBigDecimal(1, 2),
            "getBigDecimal(scale=0)", rs -> rs.getBigDecimal(1, 0),
            "getObject(Float)", rs -> rs.getObject(1, Float.class),
            "getObject(Double)", rs -> rs.getObject(1, Double.class),
            "getObject(BigDecimal)", rs -> rs.getObject(1, BigDecimal.class),
            "getObject(Number)", rs -> rs.getObject(1, Number.class));

    @BeforeAll
    static void createUserTypes(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
        }
    }

    @Test
    void getStringRoundTrip(TestDatabase db) throws Exception {
        check(db, STRING, STRING_GETTERS);
    }

    @Test
    void getBytesRoundTrip(TestDatabase db) throws Exception {
        check(db, BYTES, BYTES_GETTERS);
    }

    @Test
    void getIntegerRoundTrip(TestDatabase db) throws Exception {
        check(db, INTEGER, INTEGER_GETTERS);
    }

    @Test
    void getDecimalRoundTrip(TestDatabase db) throws Exception {
        check(db, DECIMAL, DECIMAL_GETTERS);
    }

    @Test
    void getterCoverage() {
        assertCoverage(STRING, STRING_GETTERS, STRING_EXCLUSIONS);
        assertCoverage(BYTES, BYTES_GETTERS, Set.of());
        assertCoverage(INTEGER, INTEGER_GETTERS, Set.of());
        assertCoverage(DECIMAL, DECIMAL_GETTERS, Set.of());
    }

    private static void check(TestDatabase db, String resource,
            Map<String, RoundTrip.RowGetter> getters) throws Exception {
        try (Connection connection = db.connect()) {
            RoundTrip.check(connection, resource, getters);
        }
    }

    private static void assertCoverage(String resource, Map<String, RoundTrip.RowGetter> getters,
            Set<String> exclusions) {
        Set<String> expected = Arrays.stream(TestData.header(resource)).skip(3)
                .flatMap(cell -> Arrays.stream(cell.split("\\|")))
                .collect(Collectors.toSet());
        assertTrue(expected.containsAll(exclusions), () -> resource + " exclusions: " + exclusions);
        expected.removeAll(exclusions);
        assertEquals(expected, getters.keySet(), resource);
    }
}
