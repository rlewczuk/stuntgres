package org.stuntgres;

import java.io.IOException;
import java.io.InputStream;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.DriverPropertyInfo;
import java.sql.SQLException;
import java.util.Properties;
import java.util.logging.Logger;
import org.stuntgres.core.DriverUrl;
import org.stuntgres.jdbc.PgConnection;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** The JDBC driver for {@code jdbc:stuntgres:} URLs. */
public class Driver implements java.sql.Driver {
    private static final int MAJOR_VERSION;
    private static final int MINOR_VERSION;
    private static final Object REGISTRATION_LOCK = new Object();
    private static Driver registered;

    static {
        Properties version = new Properties();
        try (InputStream resource = Driver.class.getResourceAsStream("version.properties")) {
            if (resource == null) {
                throw new IOException("Missing org/stuntgres/version.properties");
            }
            version.load(resource);
        } catch (IOException failure) {
            throw new ExceptionInInitializerError(failure);
        }
        String text = version.getProperty("version");
        int majorEnd = text.indexOf('.');
        int minorEnd = text.indexOf('.', majorEnd + 1);
        MAJOR_VERSION = Integer.parseInt(text, 0, majorEnd, 10);
        MINOR_VERSION = Integer.parseInt(text, majorEnd + 1,
                minorEnd < 0 ? text.length() : minorEnd, 10);
        try {
            register();
        } catch (SQLException failure) {
            throw new ExceptionInInitializerError(failure);
        }
    }

    /** Creates a driver instance for direct use or service loading. */
    public Driver() {
    }

    @Override
    public Connection connect(String url, Properties info) throws SQLException {
        if (url == null) {
            throw new SQLException("url is null");
        }
        if (!DriverUrl.hasPrefix(url)) {
            return null;
        }
        if (info != null) {
            for (Object value : info.values()) {
                if (!(value instanceof String)) {
                    throw new PSQLException("Connection property values must be strings.",
                            PSQLState.UNEXPECTED_ERROR);
                }
            }
        }
        Properties properties = parseURL(url, info);
        if (properties == null) {
            throw new PSQLException("Unable to parse URL", PSQLState.UNEXPECTED_ERROR);
        }
        return new PgConnection(properties, url);
    }

    @Override
    public boolean acceptsURL(String url) {
        return parseURL(url, null) != null;
    }

    @Override
    public DriverPropertyInfo[] getPropertyInfo(String url, Properties info) {
        Properties properties = parseURL(url, info);
        if (properties == null) {
            properties = info == null ? PropertyMetadata.EMPTY : info;
        }
        PGProperty[] order = PropertyMetadata.ORDER;
        DriverPropertyInfo[] rows = new DriverPropertyInfo[order.length];
        for (int i = 0; i < rows.length; i++) {
            rows[i] = order[i].toDriverPropertyInfo(properties);
        }
        return rows;
    }

    @Override
    public int getMajorVersion() {
        return MAJOR_VERSION;
    }

    @Override
    public int getMinorVersion() {
        return MINOR_VERSION;
    }

    @Override
    public boolean jdbcCompliant() {
        return false;
    }

    @Override
    public Logger getParentLogger() {
        return Logger.getLogger("org.stuntgres");
    }

    /** Parses a stuntgres URL over the supplied defaults, or returns null if it does not parse. */
    public static Properties parseURL(String url, Properties defaults) {
        return DriverUrl.parse(url, defaults);
    }

    /**
     * Registers a new driver instance with {@link DriverManager}.
     *
     * @throws IllegalStateException if already registered
     * @throws SQLException if registration fails
     */
    public static void register() throws SQLException {
        synchronized (REGISTRATION_LOCK) {
            if (registered != null) {
                throw new IllegalStateException("Driver is already registered");
            }
            Driver instance = new Driver();
            DriverManager.registerDriver(instance);
            registered = instance;
        }
    }

    /**
     * Removes the instance registered by this class from {@link DriverManager}.
     *
     * @throws IllegalStateException if not registered
     * @throws SQLException if deregistration fails
     */
    public static void deregister() throws SQLException {
        synchronized (REGISTRATION_LOCK) {
            if (registered == null) {
                throw new IllegalStateException("Driver is not registered");
            }
            DriverManager.deregisterDriver(registered);
            registered = null;
        }
    }

    /** Tells whether this class has registered a driver instance. */
    public static boolean isRegistered() {
        synchronized (REGISTRATION_LOCK) {
            return registered != null;
        }
    }

    private static final class PropertyMetadata {
        private static final PGProperty[] ORDER = PGProperty.values();
        private static final Properties EMPTY = new Properties();
    }
}
