package org.stuntgres;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Properties;
import java.util.concurrent.ThreadLocalRandom;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.regex.Pattern;

/**
 * Owns one cluster name that no other caller uses. Connections opened through the
 * helper are remembered; {@link #close()} closes the ones still open and then drops the
 * cluster. Native mode only; the class depends on no test framework.
 *
 * <p>A name is a valid prefix, the process id, a counter for this JVM and eight random
 * hexadecimal digits. Creating a helper loads and creates nothing; the first
 * connection does.
 */
public final class IsolatedCluster implements AutoCloseable {
    private static final int PORT = 5432;
    private static final String DEFAULT_DATABASE = "test";
    private static final Pattern PREFIX = Pattern.compile("[a-z][a-z0-9]{0,31}");
    private static final AtomicInteger COUNTER = new AtomicInteger();

    private final String name;
    private final List<Connection> connections = new ArrayList<>();
    private boolean dropped;

    private IsolatedCluster(String name) {
        this.name = name;
    }

    /**
     * Returns a helper for a new cluster with the prefix {@code test}.
     *
     * @return the helper
     */
    public static IsolatedCluster create() {
        return create("test");
    }

    /**
     * Returns a helper for a new cluster.
     *
     * @param prefix the first part of the cluster name: a lowercase letter followed by
     *        up to 31 lowercase letters or digits
     * @return the helper
     * @throws IllegalArgumentException when the prefix is null or does not match
     */
    public static IsolatedCluster create(String prefix) {
        if (prefix == null || !PREFIX.matcher(prefix).matches()) {
            throw new IllegalArgumentException("The cluster name prefix must match "
                    + PREFIX.pattern() + ": " + prefix);
        }
        int counter = COUNTER.incrementAndGet();
        String suffix = String.format(Locale.ROOT, "%08x",
                ThreadLocalRandom.current().nextInt());
        String name = prefix + "-" + ProcessHandle.current().pid() + "-" + counter + "-"
                + suffix;
        return new IsolatedCluster(name);
    }

    /**
     * Returns the cluster name.
     *
     * @return the name
     */
    public String name() {
        return name;
    }

    /**
     * Returns the port of the cluster.
     *
     * @return the port, 5432
     */
    public int port() {
        return PORT;
    }

    /**
     * Returns the JDBC URL of the cluster's {@code test} database.
     *
     * @return the URL
     */
    public String url() {
        return url(DEFAULT_DATABASE);
    }

    /**
     * Returns the JDBC URL of one database of the cluster.
     *
     * @param database the database name
     * @return the URL
     */
    public String url(String database) {
        return "jdbc:stuntgres://" + name + ":" + PORT + "/" + database;
    }

    /**
     * Opens a connection to the cluster's {@code test} database and remembers it.
     *
     * @return the connection; {@link #close()} closes it if the caller does not
     * @throws SQLException when the connection fails
     */
    public Connection connect() throws SQLException {
        Connection connection = DriverManager.getConnection(url());
        connections.add(connection);
        return connection;
    }

    /**
     * Opens a connection to one database of the cluster and remembers it.
     *
     * @param database the database name
     * @param info the connection properties
     * @return the connection; {@link #close()} closes it if the caller does not
     * @throws SQLException when the connection fails
     */
    public Connection connect(String database, Properties info) throws SQLException {
        Connection connection = DriverManager.getConnection(url(database), info);
        connections.add(connection);
        return connection;
    }

    /**
     * Closes the remembered connections that are still open and drops the cluster. A
     * failure to close a connection is rethrown and leaves the cluster in place; so does
     * a failed drop, which a later call can retry. After the drop succeeds, every later
     * call does nothing.
     *
     * @throws SQLException when closing a remembered connection fails, or when the drop
     *         fails because a connection opened elsewhere is still open ({@code 55006})
     */
    @Override
    public void close() throws SQLException {
        if (dropped) {
            return;
        }
        SQLException first = null;
        for (Connection connection : connections) {
            try {
                if (!connection.isClosed()) {
                    connection.close();
                }
            } catch (SQLException e) {
                if (first == null) {
                    first = e;
                } else {
                    first.addSuppressed(e);
                }
            }
        }
        connections.clear();
        if (first != null) {
            throw first;
        }
        Stuntgres.dropCluster(name);
        dropped = true;
    }
}