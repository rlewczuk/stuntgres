package org.stuntgres.ds;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertThrowsExactly;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.ObjectInputStream;
import java.io.ObjectOutputStream;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.sql.SQLException;
import javax.sql.DataSource;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.PGProperty;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PSQLException;

@UnitTest
class PGSimpleDataSourceTest {
    private static final String OMITTED = "jdbc:stuntgres://a:1,b/d+b?ApplicationName=x";
    private static final String EXPLICIT = "jdbc:stuntgres://a:1,b:5432/d+b?ApplicationName=x";
    private static final String CREDENTIAL_INPUT =
        "jdbc:stuntgres://a:1,b/d+b?ApplicationName=x&user=u&password=p%3F%26%2B";
    private static final String TEST_PASSWORD = "p?&+";

    @Test
    void defaults() {
        PGSimpleDataSource source = new PGSimpleDataSource();
        // pgjdbc 42.7.13 fresh bean getters; getUrl uses the Stuntgres prefix here.
        assertEquals("localhost", source.getServerName());
        assertEquals(0, source.getPortNumber());
        assertEquals("", source.getDatabaseName());
        assertNull(source.getUser());
        assertNull(source.getPassword());
        assertEquals("jdbc:stuntgres://localhost/", source.getUrl());
    }

    @Test
    void urlFromState() {
        PGSimpleDataSource source = configuredSource();
        // pgjdbc 42.7.13 getUrl omits port zero and encodes the database space as '+'.
        assertEquals(OMITTED, source.getUrl());
        assertEquals(OMITTED, source.getURL());
    }

    @Test
    void hostTokensRoundTrip() {
        PGSimpleDataSource source = new PGSimpleDataSource();
        String[] hosts = {"db.example", "192.0.2.17", "[2001:0DB8::1]", "[::ffff:192.0.2.17]",
            "cluster_東京+blue%2d"};
        source.setServerNames(hosts);
        source.setPortNumbers(new int[] {5440, 0, 5432, 0, 6543});
        source.setDatabaseName("db name");
        source.setProperty(PGProperty.APPLICATION_NAME, "hello world");
        String url = "jdbc:stuntgres://db.example:5440,192.0.2.17,[2001:0DB8::1]:5432,"
            + "[::ffff:192.0.2.17],cluster_東京+blue%2d:6543/db+name?ApplicationName=hello+world";
        assertEquals(url, source.getUrl());

        PGSimpleDataSource parsed = new PGSimpleDataSource();
        parsed.setUrl(url);
        assertArrayEquals(hosts, parsed.getServerNames());
        assertArrayEquals(new int[] {5440, 5432, 5432, 5432, 6543}, parsed.getPortNumbers());
        assertEquals("db name", parsed.getDatabaseName());
        assertEquals("hello world", parsed.getProperty(PGProperty.APPLICATION_NAME));
        assertEquals("jdbc:stuntgres://db.example:5440,192.0.2.17:5432,[2001:0DB8::1]:5432,"
            + "[::ffff:192.0.2.17]:5432,cluster_東京+blue%2d:6543/db+name?ApplicationName="
            + "hello+world", parsed.getUrl());

        parsed.setUrl("jdbc:stuntgres://[fe80::1%25eth0]/");
        assertEquals("jdbc:stuntgres://[fe80::1%25eth0]:5432/", parsed.getUrl());
        parsed.setPortNumber(0);
        assertEquals("jdbc:stuntgres://[fe80::1%25eth0]/", parsed.getUrl());
    }

    @Test
    void emptyHostsMustRetainTheirSlots() {
        PGSimpleDataSource source = new PGSimpleDataSource();
        // Setters default empty names; the stored array exposes the raw slots.
        source.getServerNames()[0] = "";
        assertEquals("jdbc:stuntgres:///", source.getUrl());
        source.setServerNames(new String[] {"a", "localhost", "b"});
        source.getServerNames()[1] = "";
        source.setPortNumbers(new int[] {0, 0, 0});
        String interior = "jdbc:stuntgres://a,,b/";
        assertEquals(interior, source.getUrl());
        PGSimpleDataSource parsed = new PGSimpleDataSource();
        parsed.setUrl(interior);
        assertEquals("jdbc:stuntgres://a:5432,:5432,b:5432/", parsed.getUrl());

        source.setServerNames(new String[] {"a", "localhost"});
        source.getServerNames()[1] = "";
        source.setPortNumbers(new int[] {0, 5440});
        String finalWithPort = "jdbc:stuntgres://a,:5440/";
        assertEquals(finalWithPort, source.getUrl());
        parsed.setUrl(finalWithPort);
        assertEquals("jdbc:stuntgres://a:5432,localhost:5440/", parsed.getUrl());
        source.getPortNumbers()[1] = 0;
        assertInvalidHostUrls(source);
    }

    @Test
    void invalidHostsFailLocallyWithoutChangingState()
        throws SQLException, IOException, ClassNotFoundException {
        PGSimpleDataSource source = configuredSource();
        source.setPassword(TEST_PASSWORD);
        source.setServerName("[2001:db8::1");
        assertEquals("Server and port counts must match",
            assertThrowsExactly(IllegalArgumentException.class, source::getUrl).getMessage());
        source.setPortNumber(0);
        assertInvalidHostUrls(source);

        source.setServerNames(new String[] {"a", "[2001:db8::gg]"});
        source.setPortNumbers(new int[] {1, 0});
        assertInvalidHostUrls(source);
        source.setProperty("PGHOST", "a,west coast");
        assertInvalidHostUrls(source);
        source.setProperty(PGProperty.PG_HOST, "a,west%2G");
        assertInvalidHost(source::getConnection);
        assertInvalidHost(() -> source.getConnection(source.getUser(), source.getPassword()));
        assertInvalidHostState(source);
        assertInvalidHostState(serializedCopy(source));
    }

    @Test
    void setUrlRoundTrip() {
        PGSimpleDataSource source = configuredSource();
        source.setPassword(TEST_PASSWORD);
        assertEquals(OMITTED, source.getUrl());
        source.setPortNumbers(new int[] {1, 5432});
        assertEquals(EXPLICIT, source.getUrl());

        // pgjdbc 42.7.13 setUrl normalizes omitted ports to 5432 on a fresh bean.
        for (String input : new String[] {OMITTED, EXPLICIT}) {
            PGSimpleDataSource parsed = new PGSimpleDataSource();
            parsed.setUrl(input);
            assertNormalizedUrlState(parsed);
            assertNull(parsed.getUser());
            assertNull(parsed.getPassword());
        }

        PGSimpleDataSource credentialed = new PGSimpleDataSource();
        credentialed.setURL(CREDENTIAL_INPUT);
        assertNormalizedUrlState(credentialed);
        assertEquals("u", credentialed.getUser());
        assertEquals(TEST_PASSWORD, credentialed.getPassword());

        assertThrows(IllegalArgumentException.class, () -> credentialed.setUrl("jdbc:other:x"));
        String malformed = "jdbc:stuntgres://a:0/db?password=p%3F%26%2B";
        IllegalArgumentException failure = assertThrows(IllegalArgumentException.class,
            () -> credentialed.setUrl(malformed));
        String diagnostic = String.valueOf(failure.getMessage());
        assertFalse(diagnostic.contains(malformed), "Diagnostic leaked the input URL");
        assertFalse(diagnostic.contains("p%3F%26%2B"), "Diagnostic leaked the encoded password");
        assertFalse(diagnostic.contains(TEST_PASSWORD), "Diagnostic leaked the decoded password");
        assertNull(failure.getCause());
        assertNormalizedUrlState(credentialed);
        assertEquals("u", credentialed.getUser());
        assertEquals(TEST_PASSWORD, credentialed.getPassword());

        credentialed.setProperty(PGProperty.PREPARE_THRESHOLD, "3");
        credentialed.setUrl("jdbc:stuntgres://c/replacement?PGDBNAME=fresh+db&ApplicationName=y");
        assertArrayEquals(new String[] {"c"}, credentialed.getServerNames());
        assertArrayEquals(new int[] {5432}, credentialed.getPortNumbers());
        assertEquals("fresh db", credentialed.getDatabaseName());
        assertEquals("y", credentialed.getProperty(PGProperty.APPLICATION_NAME));
        assertNull(credentialed.getUser());
        assertNull(credentialed.getPassword());
        assertEquals("5", credentialed.getProperty(PGProperty.PREPARE_THRESHOLD));
        assertEquals("jdbc:stuntgres://c:5432/fresh+db?ApplicationName=y", credentialed.getUrl());
    }

    @Test
    void propertyByName() throws SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        source.setProperty("prepareThreshold", "3");
        assertEquals("3", source.getProperty("prepareThreshold"));
        assertEquals("3", source.getProperty(PGProperty.PREPARE_THRESHOLD));
        source.setProperty(PGProperty.PREPARE_THRESHOLD, "4");
        assertEquals("4", source.getProperty("prepareThreshold"));

        source.setProperty("user", "u");
        source.setProperty("password", TEST_PASSWORD);
        source.setProperty("PGHOST", "a,b");
        source.setProperty("PGPORT", "1,0");
        source.setProperty("PGDBNAME", "d b");
        assertEquals("u", source.getUser());
        assertEquals(TEST_PASSWORD, source.getPassword());
        assertArrayEquals(new String[] {"a", "b"}, source.getServerNames());
        assertArrayEquals(new int[] {1, 0}, source.getPortNumbers());
        assertEquals("d b", source.getDatabaseName());
        assertEquals("u", source.getProperty("user"));
        assertEquals(TEST_PASSWORD, source.getProperty("password"));
        assertEquals("a,b", source.getProperty("PGHOST"));
        assertEquals("1,0", source.getProperty("PGPORT"));
        assertEquals("d b", source.getProperty("PGDBNAME"));

        // pgjdbc 42.7.13 getProperty("unrecognized") reports this class, state and text.
        PSQLException getFailure = assertSqlState(PSQLException.class, "22023",
            () -> source.getProperty("unrecognized"));
        assertEquals("Unsupported property name: unrecognized", getFailure.getMessage());
        PSQLException setFailure = assertSqlState(PSQLException.class, "22023",
            () -> source.setProperty("unrecognized", "dummy-value"));
        assertEquals("Unsupported property name: unrecognized", setFailure.getMessage());
    }

    @Test
    void loginTimeoutPair() throws SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        // pgjdbc 42.7.13 getLoginTimeout defaults to zero; setLoginTimeout stores seconds.
        assertEquals(0, source.getLoginTimeout());
        source.setLoginTimeout(4);
        assertEquals(4, source.getLoginTimeout());
        assertEquals("4", source.getProperty("loginTimeout"));

        // pgjdbc 42.7.13 getLogWriter stays null after setLogWriter.
        assertNull(source.getLogWriter());
        try (PrintWriter writer = new PrintWriter(new StringWriter())) {
            source.setLogWriter(writer);
            assertNull(source.getLogWriter());
        }
        assertEquals("org.stuntgres", source.getParentLogger().getName());
        assertEquals("Non-Pooling DataSource from stuntgres JDBC Driver", source.getDescription());
    }

    @Test
    void wrapper() throws SQLException {
        PGSimpleDataSource source = new PGSimpleDataSource();
        assertTrue(source.isWrapperFor(DataSource.class));
        assertSame(source, source.unwrap(DataSource.class));
        assertFalse(source.isWrapperFor(String.class));
        // pgjdbc 42.7.13 unwrap(String.class) throws a plain SQLException with this text.
        SQLException failure = assertSqlState(SQLException.class, null,
            () -> source.unwrap(String.class));
        assertEquals("Cannot unwrap to java.lang.String", failure.getMessage());
    }

    @Test
    void serializable() throws IOException, ClassNotFoundException {
        PGSimpleDataSource source = configuredSource();
        source.setPassword(TEST_PASSWORD);
        PGSimpleDataSource restored = serializedCopy(source);
        assertArrayEquals(new String[] {"a", "b"}, restored.getServerNames());
        assertArrayEquals(new int[] {1, 0}, restored.getPortNumbers());
        assertEquals("d b", restored.getDatabaseName());
        assertEquals("u", restored.getUser());
        assertEquals(TEST_PASSWORD, restored.getPassword());
        assertEquals("x", restored.getProperty(PGProperty.APPLICATION_NAME));
        assertEquals(OMITTED, restored.getUrl());
    }

    private static void assertInvalidHostState(PGSimpleDataSource source) {
        assertInvalidHostUrls(source);
        assertArrayEquals(new String[] {"a", "west%2G"}, source.getServerNames());
        assertArrayEquals(new int[] {1, 0}, source.getPortNumbers());
        assertEquals("d b", source.getDatabaseName());
        assertEquals("u", source.getUser());
        assertEquals(TEST_PASSWORD, source.getPassword());
        assertEquals("x", source.getProperty(PGProperty.APPLICATION_NAME));
    }

    private static void assertInvalidHostUrls(PGSimpleDataSource source) {
        assertInvalidHost(source::getUrl);
        assertInvalidHost(source::getURL);
    }

    private static void assertInvalidHost(Executable operation) {
        IllegalArgumentException failure =
            assertThrowsExactly(IllegalArgumentException.class, operation);
        assertEquals("Invalid DataSource host", failure.getMessage());
        assertNull(failure.getCause());
    }

    private static PGSimpleDataSource serializedCopy(PGSimpleDataSource source)
        throws IOException, ClassNotFoundException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ObjectOutputStream out = new ObjectOutputStream(bytes)) {
            out.writeObject(source);
        }
        try (ObjectInputStream in = new ObjectInputStream(
            new ByteArrayInputStream(bytes.toByteArray()))) {
            return (PGSimpleDataSource) in.readObject();
        }
    }

    private static PGSimpleDataSource configuredSource() {
        PGSimpleDataSource source = new PGSimpleDataSource();
        source.setServerNames(new String[] {"a", "b"});
        source.setPortNumbers(new int[] {1, 0});
        source.setDatabaseName("d b");
        source.setUser("u");
        source.setProperty(PGProperty.APPLICATION_NAME, "x");
        return source;
    }

    private static void assertNormalizedUrlState(PGSimpleDataSource source) {
        assertArrayEquals(new String[] {"a", "b"}, source.getServerNames());
        assertArrayEquals(new int[] {1, 5432}, source.getPortNumbers());
        assertEquals("d b", source.getDatabaseName());
        assertEquals("x", source.getProperty(PGProperty.APPLICATION_NAME));
        assertEquals(EXPLICIT, source.getUrl());
    }
}
