package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.SQLException;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class DsIgnoredTransportTest {
    // JDBC-CORE §3.6: canonical keys and exact public bean signatures.
    private static final List<Property> PROPERTIES = List.of(
        new Property("authenticationPluginClassName", String.class,
            "getAuthenticationPluginClassName", "setAuthenticationPluginClassName"),
        new Property("channelBinding", String.class, "getChannelBinding", "setChannelBinding"),
        new Property("gssEncMode", String.class, "getGssEncMode", "setGssEncMode"),
        new Property("gsslib", String.class, "getGssLib", "setGssLib"),
        new Property("gssResponseTimeout", int.class,
            "getGssResponseTimeout", "setGssResponseTimeout"),
        new Property("gssUseDefaultCreds", boolean.class,
            "getGssUseDefaultCreds", "setGssUseDefaultCreds"),
        new Property("jaasApplicationName", String.class,
            "getJaasApplicationName", "setJaasApplicationName"),
        new Property("jaasLogin", boolean.class, "getJaasLogin", "setJaasLogin"),
        new Property("kerberosServerName", String.class,
            "getKerberosServerName", "setKerberosServerName"),
        new Property("pemKeyAlgorithm", String.class,
            List.of("getPemKeyAlgo", "getPemKeyAlgorithm"),
            List.of("setPemKeyAlgo", "setPemKeyAlgorithm")),
        new Property("requireAuth", String.class, "getRequireAuth", "setRequireAuth"),
        new Property("scramMaxIterations", int.class,
            "getScramMaxIterations", "setScramMaxIterations"),
        new Property("ssl", boolean.class, List.of("getSsl", "isSsl"), List.of("setSsl")),
        new Property("sslcert", String.class,
            List.of("getSslCert", "getSslcert"), List.of("setSslCert", "setSslcert")),
        new Property("sslfactory", String.class, "getSslfactory", "setSslfactory"),
        new Property("sslfactoryarg", String.class,
            List.of("getSslFactoryArg", "getSslfactoryarg"),
            List.of("setSslFactoryArg", "setSslfactoryarg")),
        new Property("sslhostnameverifier", String.class,
            List.of("getSslHostnameVerifier", "getSslhostnameverifier"),
            List.of("setSslHostnameVerifier", "setSslhostnameverifier")),
        new Property("sslkey", String.class,
            List.of("getSslKey", "getSslkey"), List.of("setSslKey", "setSslkey")),
        new Property("sslmode", String.class,
            List.of("getSslMode", "getSslmode"), List.of("setSslMode", "setSslmode")),
        new Property("sslNegotiation", String.class, "getSslNegotiation", "setSslNegotiation"),
        new Property("sslpassword", String.class,
            List.of("getSslPassword", "getSslpassword"),
            List.of("setSslPassword", "setSslpassword")),
        new Property("sslpasswordcallback", String.class,
            List.of("getSslPasswordCallback", "getSslpasswordcallback"),
            List.of("setSslPasswordCallback", "setSslpasswordcallback")),
        new Property("sslResponseTimeout", int.class,
            "getSslResponseTimeout", "setSslResponseTimeout"),
        new Property("sslrootcert", String.class,
            List.of("getSslRootCert", "getSslrootcert"),
            List.of("setSslRootCert", "setSslrootcert")),
        new Property("sspiServiceClass", String.class,
            "getSspiServiceClass", "setSspiServiceClass"),
        new Property("useSpnego", boolean.class, "getUseSpNego", "setUseSpNego"));

    @Test
    void everyAccessorRoundTrips() throws ReflectiveOperationException, SQLException {
        for (Property property : PROPERTIES) {
            boolean bool = property.type() == boolean.class;
            boolean integer = property.type() == int.class;
            Object value = bool ? true : integer ? 7 : "v";
            String seed = bool ? "false" : integer ? "6" : "before";
            String stored = bool ? "true" : integer ? "7" : "v";
            for (String setter : property.setters()) {
                PGSimpleDataSource source = new PGSimpleDataSource();
                source.setProperty(property.key(), seed);
                PGSimpleDataSource.class.getMethod(setter, property.type()).invoke(source, value);
                for (String getter : property.getters()) {
                    assertEquals(value, read(source, getter), setter + " -> " + getter);
                }
                assertEquals(stored, source.getProperty(property.key()), setter);
            }
        }
    }

    @Test
    void accessorNamesMatchTheList() throws ReflectiveOperationException {
        Set<String> expectedNames = new TreeSet<>();
        for (Property property : PROPERTIES) {
            expectedNames.addAll(property.getters());
            expectedNames.addAll(property.setters());
        }

        Class<?> tier = Class.forName("org.stuntgres.ds.common.DsIgnoredTransport");
        Set<String> actualNames = new TreeSet<>();
        int publicCount = 0;
        for (Method method : tier.getDeclaredMethods()) {
            if (Modifier.isPublic(method.getModifiers())) {
                actualNames.add(method.getName());
                publicCount++;
            }
        }
        assertEquals(expectedNames, actualNames);
        assertEquals(71, publicCount);

        for (Property property : PROPERTIES) {
            for (String getter : property.getters()) {
                assertPublicInstance(tier.getDeclaredMethod(getter), property.type());
            }
            for (String setter : property.setters()) {
                assertPublicInstance(tier.getDeclaredMethod(setter, property.type()), void.class);
            }
        }
    }

    @Test
    void defaultsComeFromPGProperty() throws ReflectiveOperationException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        assertEquals("prefer", read(source, "getChannelBinding"));
        assertEquals(5000, read(source, "getGssResponseTimeout"));
        assertEquals(true, read(source, "getJaasLogin"));
    }

    private static Object read(PGSimpleDataSource source, String getter)
            throws ReflectiveOperationException {
        return PGSimpleDataSource.class.getMethod(getter).invoke(source);
    }

    private static void assertPublicInstance(Method method, Class<?> returnType) {
        assertTrue(Modifier.isPublic(method.getModifiers()), method.getName());
        assertFalse(Modifier.isStatic(method.getModifiers()), method.getName());
        assertEquals(returnType, method.getReturnType(), method.getName());
    }

    private record Property(String key, Class<?> type, List<String> getters, List<String> setters) {
        private Property(String key, Class<?> type, String getter, String setter) {
            this(key, type, List.of(getter), List.of(setter));
        }
    }
}
