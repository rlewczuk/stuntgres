package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.sql.SQLException;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.stuntgres.jdbc.PreferQueryMode;
import org.stuntgres.testing.UnitTest;

@UnitTest
class DsIgnoredTuningTest {
    // JDBC-CORE §3.6: canonical keys and exact public bean signatures.
    private static final List<Property> PROPERTIES = List.of(
        new Property("adaptiveFetch", boolean.class, "getAdaptiveFetch", "setAdaptiveFetch"),
        new Property("adaptiveFetchMaximum", int.class,
            "getAdaptiveFetchMaximum", "setAdaptiveFetchMaximum"),
        new Property("adaptiveFetchMinimum", int.class,
            "getAdaptiveFetchMinimum", "setAdaptiveFetchMinimum"),
        new Property("assumeMinServerVersion", String.class,
            "getAssumeMinServerVersion", "setAssumeMinServerVersion"),
        new Property("binaryTransfer", boolean.class, "getBinaryTransfer", "setBinaryTransfer"),
        new Property("binaryTransferDisable", String.class,
            "getBinaryTransferDisable", "setBinaryTransferDisable"),
        new Property("binaryTransferEnable", String.class,
            "getBinaryTransferEnable", "setBinaryTransferEnable"),
        new Property("cancelSignalTimeout", int.class,
            "getCancelSignalTimeout", "setCancelSignalTimeout"),
        new Property("classLoaderStrategy", String.class,
            "getClassLoaderStrategy", "setClassLoaderStrategy"),
        new Property("connectExecutor", String.class, "getConnectExecutor", "setConnectExecutor"),
        new Property("connectExecutorArg", String.class,
            "getConnectExecutorArg", "setConnectExecutorArg"),
        new Property("connectTimeout", int.class, "getConnectTimeout", "setConnectTimeout"),
        new Property("databaseMetadataCacheFields", int.class,
            "getDatabaseMetadataCacheFields", "setDatabaseMetadataCacheFields"),
        new Property("databaseMetadataCacheFieldsMiB", int.class,
            "getDatabaseMetadataCacheFieldsMiB", "setDatabaseMetadataCacheFieldsMiB"),
        new Property("flushCacheOnDdl", boolean.class,
            "getFlushCacheOnDdl", "setFlushCacheOnDdl"),
        new Property("groupStartupParameters", boolean.class,
            "getGroupStartupParameters", "setGroupStartupParameters"),
        new Property("hostRecheckSeconds", int.class,
            "getHostRecheckSeconds", "setHostRecheckSeconds"),
        new Property("loadBalanceHosts", boolean.class,
            List.of("getLoadBalanceHosts", "isLoadBalanceHosts"), List.of("setLoadBalanceHosts")),
        new Property("localSocketAddress", String.class,
            "getLocalSocketAddress", "setLocalSocketAddress"),
        new Property("loggerFile", String.class, "getLoggerFile", "setLoggerFile"),
        new Property("loggerLevel", String.class, "getLoggerLevel", "setLoggerLevel"),
        new Property("logUnclosedConnections", boolean.class,
            List.of("getLogUnclosedConnections", "isLogUnclosedConnections"),
            List.of("setLogUnclosedConnections")),
        new Property("maxResultBuffer", String.class, "getMaxResultBuffer", "setMaxResultBuffer"),
        new Property("maxSendBufferSize", int.class, "getMaxSendBufferSize", "setMaxSendBufferSize"),
        new Property("preferQueryMode", PreferQueryMode.class,
            "getPreferQueryMode", "setPreferQueryMode"),
        new Property("preparedStatementCacheQueries", int.class,
            "getPreparedStatementCacheQueries", "setPreparedStatementCacheQueries"),
        new Property("preparedStatementCacheSizeMiB", int.class,
            "getPreparedStatementCacheSizeMiB", "setPreparedStatementCacheSizeMiB"),
        new Property("prepareThreshold", int.class, "getPrepareThreshold", "setPrepareThreshold"),
        new Property("protocolVersion", int.class, "getProtocolVersion", "setProtocolVersion"),
        new Property("receiveBufferSize", int.class,
            List.of("getReceiveBufferSize", "getRecvBufferSize"),
            List.of("setReceiveBufferSize", "setRecvBufferSize")),
        new Property("replication", String.class, "getReplication", "setReplication"),
        new Property("reWriteBatchedInserts", boolean.class,
            List.of("getReWriteBatchedInserts", "isReWriteBatchedInserts"),
            List.of("setReWriteBatchedInserts")),
        new Property("reWriteBatchedInsertsSize", int.class,
            "getReWriteBatchedInsertsSize", "setReWriteBatchedInsertsSize"),
        new Property("sendBufferSize", int.class, "getSendBufferSize", "setSendBufferSize"),
        new Property("socketFactory", String.class, "getSocketFactory", "setSocketFactory"),
        new Property("socketFactoryArg", String.class, "getSocketFactoryArg", "setSocketFactoryArg"),
        new Property("socketTimeout", int.class, "getSocketTimeout", "setSocketTimeout"),
        new Property("targetServerType", String.class, "getTargetServerType", "setTargetServerType"),
        new Property("tcpKeepAlive", boolean.class,
            List.of("getTcpKeepAlive", "isTcpKeepAlive"), List.of("setTcpKeepAlive")),
        new Property("tcpNoDelay", boolean.class, "getTcpNoDelay", "setTcpNoDelay"),
        new Property("unknownLength", int.class, "getUnknownLength", "setUnknownLength"));

    @Test
    void everyAccessorRoundTrips() throws ReflectiveOperationException, SQLException {
        for (Property property : PROPERTIES) {
            boolean bool = property.type() == boolean.class;
            boolean integer = property.type() == int.class;
            boolean mode = property.type() == PreferQueryMode.class;
            Object value = bool ? true : integer ? 7 : mode ? PreferQueryMode.SIMPLE : "v";
            String seed = bool ? "false" : integer ? "6" : mode ? "extended" : "before";
            String stored = bool ? "true" : integer ? "7" : mode ? "simple" : "v";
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

        Class<?> tier = Class.forName("org.stuntgres.ds.common.DsIgnoredTuning");
        Set<String> actualNames = new TreeSet<>();
        int publicCount = 0;
        for (Method method : tier.getDeclaredMethods()) {
            if (Modifier.isPublic(method.getModifiers())) {
                actualNames.add(method.getName());
                publicCount++;
            }
        }
        assertEquals(expectedNames, actualNames);
        assertEquals(88, publicCount);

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
    void defaultsComeFromPGProperty() throws ReflectiveOperationException, SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        assertEquals("any", read(source, "getTargetServerType"));
        assertEquals(5, read(source, "getPrepareThreshold"));
        assertEquals(true, read(source, "getBinaryTransfer"));
        assertEquals(PreferQueryMode.EXTENDED, read(source, "getPreferQueryMode"));
        source.setProperty("preferQueryMode", "unrecognized");
        assertEquals(PreferQueryMode.EXTENDED, read(source, "getPreferQueryMode"));
        assertEquals("unrecognized", source.getProperty("preferQueryMode"));
    }

    @Test
    void protocolVersionDistinguishesAbsenceFromExplicitZero() throws Exception {
        PGSimpleDataSource source = new PGSimpleDataSource();
        String plain = "jdbc:stuntgres://localhost/";
        assertProtocol(source, 0, "3", plain);
        writeInt(source, "setProtocolVersion", 7);
        assertProtocol(source, 7, "7", plain + "?protocolVersion=7");
        writeInt(source, "setProtocolVersion", 0);
        assertProtocol(source, 0, "3", plain);
        source.setProperty("protocolVersion", "0");
        assertProtocol(source, 0, "0", plain + "?protocolVersion=0");
        String explicitPort = "jdbc:stuntgres://localhost:5432/";
        source.setUrl(plain + "?protocolVersion=%2B7");
        assertProtocol(source, 7, "+7", explicitPort + "?protocolVersion=%2B7");
        source.setUrl(plain);
        assertProtocol(source, 0, "3", explicitPort);
    }

    @Test
    void loadBalanceHostsTracksPresence() throws Exception {
        PGSimpleDataSource source = new PGSimpleDataSource();
        assertBalance(source, false, "false");
        Method setter = PGSimpleDataSource.class.getMethod("setLoadBalanceHosts", boolean.class);
        setter.invoke(source, false);
        assertBalance(source, true, "false");
        assertEquals("jdbc:stuntgres://localhost/?loadBalanceHosts=false", source.getUrl());
        setter.invoke(source, true);
        assertBalance(source, true, "true");
        source.setProperty("loadBalanceHosts", null);
        assertBalance(source, false, "false");
        source.setUrl("jdbc:stuntgres://localhost/?loadBalanceHosts=not-boolean");
        assertBalance(source, true, "not-boolean");
        source.setUrl("jdbc:stuntgres://localhost/");
        assertBalance(source, false, "false");
    }

    @Test
    void loggerFileReturnsOnlyRawBeanTextOrNull() throws Exception {
        PGSimpleDataSource source = new PGSimpleDataSource();
        Method setter = PGSimpleDataSource.class.getMethod("setLoggerFile", String.class);
        assertNull(read(source, "getLoggerFile"));
        setter.invoke(source, "logs/jdbc run.log");
        assertEquals("logs/jdbc run.log", read(source, "getLoggerFile"));
        assertEquals("logs/jdbc run.log", source.getProperty("loggerFile"));
        PGSimpleDataSource restored = new PGSimpleDataSource();
        restored.setURL(source.getURL());
        assertEquals("logs/jdbc run.log", read(restored, "getLoggerFile"));
        setter.invoke(restored, (String) null);
        assertNull(read(restored, "getLoggerFile"));
        assertNull(restored.getProperty("loggerFile"));
        assertEquals("jdbc:stuntgres://localhost:5432/", restored.getUrl());
    }

    private static Object read(PGSimpleDataSource source, String getter)
            throws ReflectiveOperationException {
        return PGSimpleDataSource.class.getMethod(getter).invoke(source);
    }

    private static void writeInt(PGSimpleDataSource source, String setter, int value)
            throws ReflectiveOperationException {
        PGSimpleDataSource.class.getMethod(setter, int.class).invoke(source, value);
    }

    private static void assertProtocol(PGSimpleDataSource source, int typed, String generic,
            String url) throws ReflectiveOperationException, SQLException {
        assertEquals(typed, read(source, "getProtocolVersion"));
        assertEquals(generic, source.getProperty("protocolVersion"));
        assertEquals(url, source.getUrl());
    }

    private static void assertBalance(PGSimpleDataSource source, boolean typed, String generic)
            throws ReflectiveOperationException, SQLException {
        assertEquals(typed, read(source, "getLoadBalanceHosts"));
        assertEquals(typed, read(source, "isLoadBalanceHosts"));
        assertEquals(generic, source.getProperty("loadBalanceHosts"));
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
