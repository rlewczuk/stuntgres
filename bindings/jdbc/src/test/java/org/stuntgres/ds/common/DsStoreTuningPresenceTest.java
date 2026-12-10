package org.stuntgres.ds.common;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.sql.SQLException;
import org.junit.jupiter.api.Test;
import org.stuntgres.PGProperty;
import org.stuntgres.ds.PGSimpleDataSource;
import org.stuntgres.testing.UnitTest;

@UnitTest
class DsStoreTuningPresenceTest {
    @Test
    void protocolDistinguishesAbsentFromExplicitZero() throws SQLException {
        BaseDataSource source = new PGSimpleDataSource();
        assertEquals(0, source.getExplicitProtocolVersionProperty());
        assertEquals("3", source.getProperty("protocolVersion"));
        assertEquals("jdbc:stuntgres://localhost/", source.getUrl());

        source.setProperty("protocolVersion", "0");
        assertEquals(0, source.getExplicitProtocolVersionProperty());
        assertEquals("0", source.getProperty(PGProperty.PROTOCOL_VERSION));
        assertEquals("jdbc:stuntgres://localhost/?protocolVersion=0", source.getUrl());

        source.setProperty(PGProperty.PROTOCOL_VERSION, null);
        assertEquals(0, source.getExplicitProtocolVersionProperty());
        assertEquals("3", source.getProperty("protocolVersion"));
        assertEquals("jdbc:stuntgres://localhost/", source.getUrl());
    }

    @Test
    void protocolParsesExplicitTextWithoutRewritingIt() {
        BaseDataSource source = new PGSimpleDataSource();
        source.setProperty(PGProperty.PROTOCOL_VERSION, "+7");
        assertEquals(7, source.getExplicitProtocolVersionProperty());
        assertEquals("+7", source.getProperty(PGProperty.PROTOCOL_VERSION));
        assertEquals("jdbc:stuntgres://localhost/?protocolVersion=%2B7", source.getUrl());

        for (String raw : new String[] {" 7", "2147483648"}) {
            source.setProperty(PGProperty.PROTOCOL_VERSION, raw);
            assertThrowsExactly(NumberFormatException.class,
                source::getExplicitProtocolVersionProperty, raw);
            assertEquals(raw, source.getProperty(PGProperty.PROTOCOL_VERSION));
        }
    }

    @Test
    void balanceDependsOnPresenceNotBooleanParsing() throws SQLException {
        BaseDataSource source = new PGSimpleDataSource();
        assertFalse(source.hasLoadBalanceHostsProperty());
        assertEquals("false", source.getProperty("loadBalanceHosts"));
        assertEquals("jdbc:stuntgres://localhost/", source.getUrl());

        for (String raw : new String[] {"false", "true", "", "garbage"}) {
            source.setProperty(PGProperty.LOAD_BALANCE_HOSTS, raw);
            assertTrue(source.hasLoadBalanceHostsProperty(), raw);
            assertEquals(raw, source.getProperty("loadBalanceHosts"));
            assertEquals("jdbc:stuntgres://localhost/?loadBalanceHosts=" + raw, source.getUrl());
        }

        source.setProperty("loadBalanceHosts", null);
        assertFalse(source.hasLoadBalanceHostsProperty());
        assertEquals("false", source.getProperty(PGProperty.LOAD_BALANCE_HOSTS));
        assertEquals("jdbc:stuntgres://localhost/", source.getUrl());
    }

    @Test
    void presenceReadersFollowUrlReplacement() {
        BaseDataSource source = new PGSimpleDataSource();
        source.setProperty(PGProperty.PROTOCOL_VERSION, "0");
        source.setProperty(PGProperty.LOAD_BALANCE_HOSTS, "true");

        source.setUrl("jdbc:stuntgres://a/first?protocolVersion=%2B7&loadBalanceHosts=false");
        assertEquals(7, source.getExplicitProtocolVersionProperty());
        assertEquals("+7", source.getProperty(PGProperty.PROTOCOL_VERSION));
        assertTrue(source.hasLoadBalanceHostsProperty());
        assertEquals("false", source.getProperty(PGProperty.LOAD_BALANCE_HOSTS));

        source.setURL("jdbc:stuntgres://b/second");
        assertEquals(0, source.getExplicitProtocolVersionProperty());
        assertEquals("3", source.getProperty(PGProperty.PROTOCOL_VERSION));
        assertFalse(source.hasLoadBalanceHostsProperty());
        assertEquals("false", source.getProperty(PGProperty.LOAD_BALANCE_HOSTS));
        assertEquals("jdbc:stuntgres://b:5432/second", source.getUrl());
    }

    @Test
    void serializationPreservesExplicitDefaultLikeValues() throws Exception {
        BaseDataSource source = new PGSimpleDataSource();
        source.setProperty(PGProperty.PROTOCOL_VERSION, "0");
        source.setProperty(PGProperty.LOAD_BALANCE_HOSTS, "false");
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream output = new ObjectOutputStream(bytes)) {
            output.writeObject(source);
        }
        try (ObjectInputStream input = new ObjectInputStream(
                new ByteArrayInputStream(bytes.toByteArray()))) {
            BaseDataSource restored = (PGSimpleDataSource) input.readObject();
            assertEquals(0, restored.getExplicitProtocolVersionProperty());
            assertEquals("0", restored.getProperty(PGProperty.PROTOCOL_VERSION));
            assertTrue(restored.hasLoadBalanceHostsProperty());
            assertEquals("false", restored.getProperty(PGProperty.LOAD_BALANCE_HOSTS));
            assertEquals(source.getUrl(), restored.getUrl());
        }
    }
}
