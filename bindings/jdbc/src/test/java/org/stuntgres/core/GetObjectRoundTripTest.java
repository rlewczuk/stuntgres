package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.net.InetAddress;
import java.net.URL;
import java.sql.Array;
import java.sql.Connection;
import java.util.Arrays;
import java.util.Map;
import java.util.Set;
import java.util.TimeZone;
import java.util.UUID;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.parallel.Isolated;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
@Isolated("Changes the JVM default time zone")
class GetObjectRoundTripTest {
    private static final String OBJECT = "get-object.tsv";
    private static final String OTHER = "get-other.tsv";

    // The eleven remaining get-other.tsv columns are not implemented here. getURL, getRef,
    // getRowId and getNClob are rejected for every value (CORE §2, TYPES §7.10, 0A000);
    // getBlob, getClob, getSQLXML, getObject(Blob), getObject(Clob), getObject(NClob) and
    // getObject(SQLXML) are deferred to JDBC-DESIGN-FEATURES (CORE §10.4 featureObject).
    private static final Set<String> OTHER_EXCLUSIONS = Set.of(
            "getURL", "getRef", "getRowId", "getNClob",
            "getBlob", "getClob", "getSQLXML",
            "getObject(Blob)", "getObject(Clob)", "getObject(NClob)", "getObject(SQLXML)");

    // Every column of get-object.tsv is implemented; the joined cell holds six class targets
    // that share one recorded rejection.
    private static Map<String, RoundTrip.RowGetter> objectGetters() {
        return Map.ofEntries(
                Map.entry("getObject", rs -> rs.getObject(1)),
                Map.entry("getObject(map)", rs -> rs.getObject(1, customMap())),
                Map.entry("getObject(Object)", rs -> rs.getObject(1, Object.class)),
                Map.entry("getObject(Character)", rs -> rs.getObject(1, Character.class)),
                Map.entry("getObject(int)", rs -> rs.getObject(1, int.class)),
                Map.entry("getObject(Map)", rs -> rs.getObject(1, Map.class)),
                Map.entry("getObject(URL)", rs -> rs.getObject(1, URL.class)),
                Map.entry("getObject(String[])", rs -> rs.getObject(1, String[].class)),
                Map.entry("getObject(UUID)", rs -> rs.getObject(1, UUID.class)),
                Map.entry("getObject(InetAddress)", rs -> rs.getObject(1, InetAddress.class)),
                Map.entry("getObject(PGobject)",
                        rs -> rs.getObject(1, valueClass("util", "PGobject"))),
                Map.entry("getObject(PGInterval)",
                        rs -> rs.getObject(1, valueClass("util", "PGInterval"))),
                Map.entry("getObject(PGmoney)",
                        rs -> rs.getObject(1, valueClass("util", "PGmoney"))),
                Map.entry("getObject(PGpoint)",
                        rs -> rs.getObject(1, valueClass("geometric", "PGpoint"))),
                Map.entry("getObject(PGbox)",
                        rs -> rs.getObject(1, valueClass("geometric", "PGbox"))),
                Map.entry("getObject(PGcircle)",
                        rs -> rs.getObject(1, valueClass("geometric", "PGcircle"))),
                Map.entry("getObject(PGline)",
                        rs -> rs.getObject(1, valueClass("geometric", "PGline"))),
                Map.entry("getObject(PGlseg)",
                        rs -> rs.getObject(1, valueClass("geometric", "PGlseg"))),
                Map.entry("getObject(PGpath)",
                        rs -> rs.getObject(1, valueClass("geometric", "PGpath"))),
                Map.entry("getObject(PGpolygon)",
                        rs -> rs.getObject(1, valueClass("geometric", "PGpolygon"))));
    }

    // Both columns share one map, so Reference applies the get-other-reference.tsv rows.
    private static Map<String, RoundTrip.RowGetter> otherGetters() {
        return Map.of(
                "getArray", rs -> rs.getArray(1),
                "getObject(Array)", rs -> rs.getObject(1, Array.class));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("jvmZones")
    void getObjectTable(String zone, TestDatabase db) throws Exception {
        check(db, zone, OBJECT, objectGetters());
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("jvmZones")
    void getArrayTable(String zone, TestDatabase db) throws Exception {
        check(db, zone, OTHER, otherGetters());
    }

    @Test
    void getterCoverage() {
        assertCoverage(OBJECT, objectGetters(), Set.of());
        assertCoverage(OTHER, otherGetters(), OTHER_EXCLUSIONS);
    }

    private static String[] jvmZones() {
        return Matrix.JVM_ZONES;
    }

    private static void check(TestDatabase db, String zone, String resource,
            Map<String, RoundTrip.RowGetter> getters) throws Exception {
        TimeZone previous = TimeZone.getDefault();
        TimeZone.setDefault(TimeZone.getTimeZone(zone));
        try (Connection connection = db.connect()) {
            RoundTrip.createUserTypes(connection);
            RoundTrip.check(connection, resource, getters);
        } finally {
            TimeZone.setDefault(previous);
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

    private static Map<String, Class<?>> customMap() {
        // The recorder's non-empty map; an empty map would be the plain getObject (TYPES §7.1).
        return Map.of("int4", Integer.class);
    }

    // Reference talks to pgjdbc; the Stuntgres modes talk to the mirrored classes (design
    // §12.1). No pgjdbc import, as in RoundTrip.PgJdbc.
    private static Class<?> valueClass(String packageName, String simpleName) {
        String base = Mode.current() == Mode.REFERENCE ? "org.postgresql" : "org.stuntgres";
        String name = base + "." + packageName + "." + simpleName;
        try {
            return Class.forName(name);
        } catch (ClassNotFoundException e) {
            throw new IllegalStateException("Missing " + name, e);
        }
    }
}