package org.stuntgres.testing;

import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.pq.Conninfo;

/** Isolated database state of one test class, with the facts needed to connect to it. */
public final class TestDatabase {
    private final Mode mode;
    private final String host;
    private final int port;
    private final String name;
    private final String user;
    private final String password;

    TestDatabase(Mode mode, String host, int port, String name, String user, String password) {
        this.mode = mode;
        this.host = host;
        this.port = port;
        this.name = name;
        this.user = user;
        this.password = password;
    }

    /**
     * Returns the mode of the run.
     *
     * @return the mode
     */
    public Mode mode() {
        return mode;
    }

    /**
     * Returns the host: an address, or in native mode the cluster name.
     *
     * @return the host
     */
    public String host() {
        return host;
    }

    /**
     * Returns the port.
     *
     * @return the port
     */
    public int port() {
        return port;
    }

    /**
     * Returns the database name.
     *
     * @return the name
     */
    public String name() {
        return name;
    }

    /**
     * Returns the role to connect as.
     *
     * @return the user name
     */
    public String user() {
        return user;
    }

    /**
     * Returns the password of {@link #user()}.
     *
     * @return the password
     */
    public String password() {
        return password;
    }

    /**
     * Returns the libpq connection string for {@code org.stuntgres.pq.PqConnection}.
     * Not available in reference mode.
     *
     * @return the connection string
     */
    public String conninfo() {
        if (mode == Mode.REFERENCE) {
            throw new IllegalStateException("no libpq connection in reference mode");
        }
        return new Conninfo().add("host", host).add("port", Integer.toString(port))
            .add("dbname", name).add("user", user).add("password", password)
            .add("sslmode", "disable").toString();
    }

    /**
     * Returns the JDBC URL: pgjdbc's in reference mode, this driver's otherwise.
     *
     * @return the URL without user and password
     */
    public String jdbcUrl() {
        String scheme = mode == Mode.REFERENCE ? "postgresql" : "stuntgres";
        return "jdbc:" + scheme + "://" + host + ":" + port + "/" + name;
    }

    /**
     * Opens a JDBC connection: through pgjdbc in reference mode, through this driver
     * otherwise.
     *
     * @return a new connection; the caller closes it
     * @throws SQLException when the connection fails
     */
    public Connection connect() throws SQLException {
        return connect(new Properties());
    }

    /**
     * Opens a JDBC connection with additional properties.
     *
     * @param extra properties added to user and password
     * @return a new connection; the caller closes it
     * @throws SQLException when the connection fails
     */
    public Connection connect(Properties extra) throws SQLException {
        Properties properties = new Properties();
        properties.putAll(extra);
        properties.setProperty("user", user);
        properties.setProperty("password", password);
        return DriverManager.getConnection(jdbcUrl(), properties);
    }
}
