package org.stuntgres.jdbc;

import java.io.IOException;
import java.io.InputStream;
import java.sql.Connection;
import java.sql.DatabaseMetaData;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.List;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.pq.PqException;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Owns the metadata chain's helpers, identification answers and wrapper rule. Callers of
 * the internal methods hold the connection lock, except {@link #hideUnprivileged()},
 * which reads a final field; literal and final-field answers take no lock.
 */
abstract class DbmdCore implements DatabaseMetaData {
    private static final String VERSION_RESOURCE = "/org/stuntgres/version.properties";

    private static final String MAX_NAME_LENGTH_SQL =
            "SELECT t.typlen - 1 FROM pg_catalog.pg_type AS t"
                    + " JOIN pg_catalog.pg_namespace AS n ON n.oid = t.typnamespace"
                    + " WHERE n.nspname = ? AND t.typname = ?";

    private static final String MAX_INDEX_KEYS_SQL =
            "SELECT s.setting FROM pg_catalog.pg_settings AS s"
                    + " WHERE s.name = ?";

    private static final String DRIVER_VERSION = readVersion();
    private static final int DRIVER_MAJOR_VERSION = majorVersion(DRIVER_VERSION);
    private static final int DRIVER_MINOR_VERSION = minorVersion(DRIVER_VERSION);

    final PgConnection connection;
    private final boolean hideUnprivileged;
    private int maxNameLength; // 0 = not read yet; the real answers are positive
    private int maxIndexKeys;

    DbmdCore(PgConnection connection) {
        this.connection = connection;
        hideUnprivileged = PGProperty.HIDE_UNPRIVILEGED_OBJECTS.getBoolean(connection.info);
    }

    private static String readVersion() {
        Properties version = new Properties();
        try (InputStream resource = DbmdCore.class.getResourceAsStream(VERSION_RESOURCE)) {
            if (resource == null) {
                throw new IOException("Missing " + VERSION_RESOURCE);
            }
            version.load(resource);
        } catch (IOException failure) {
            throw new IllegalStateException(failure);
        }
        return version.getProperty("version");
    }

    private static int majorVersion(String text) {
        int end = text.indexOf('.');
        return Integer.parseInt(text, 0, end, 10);
    }

    private static int minorVersion(String text) {
        int start = text.indexOf('.') + 1;
        int end = text.indexOf('.', start);
        return Integer.parseInt(text, start, end < 0 ? text.length() : end, 10);
    }

    final ResultSet query(String sql, String... parameters) throws SQLException {
        PreparedStatement statement = connection.prepareStatement(sql,
                ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_READ_ONLY);
        try {
            for (int i = 0; i < parameters.length; i++) {
                String value = parameters[i];
                if (value == null) {
                    statement.setNull(i + 1, Types.VARCHAR);
                } else {
                    statement.setString(i + 1, value);
                }
            }
            statement.closeOnCompletion();
            return statement.executeQuery();
        } catch (SQLException | RuntimeException | Error failure) {
            try {
                statement.close();
            } catch (SQLException | RuntimeException | Error closeFailure) {
                // Self-suppression is invalid and would mask the original failure.
                if (closeFailure != failure) {
                    failure.addSuppressed(closeFailure);
                }
            }
            throw failure;
        }
    }

    final ResultSet memory(String[] names, int[] typeOids, List<String[]> rows)
            throws SQLException {
        return new PgResultSet(null, connection, new MemoryResultData(names, typeOids, rows),
                ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_READ_ONLY,
                connection.getHoldability(), 0, 0);
    }

    final boolean otherCatalog(String catalog) throws SQLException {
        return catalog != null && !catalog.equals(connection.getCatalog());
    }

    final boolean hideUnprivileged() {
        return hideUnprivileged;
    }

    final int maxNameLength() throws SQLException {
        if (maxNameLength == 0) {
            try (ResultSet rows = query(MAX_NAME_LENGTH_SQL, "pg_catalog", "name")) {
                if (!rows.next()) {
                    throw new PSQLException("No name length was found for pg_catalog.name.",
                            PSQLState.UNEXPECTED_ERROR);
                }
                maxNameLength = rows.getInt(1);
            }
        }
        return maxNameLength;
    }

    final int maxIndexKeys() throws SQLException {
        if (maxIndexKeys == 0) {
            try (ResultSet rows = query(MAX_INDEX_KEYS_SQL, "max_index_keys")) {
                if (!rows.next()) {
                    throw new PSQLException("No max_index_keys setting was found.",
                            PSQLState.UNEXPECTED_ERROR);
                }
                maxIndexKeys = rows.getInt(1);
            }
        }
        return maxIndexKeys;
    }

    @Override
    public String getDriverName() throws SQLException {
        return "stuntgres JDBC Driver";
    }

    @Override
    public String getDriverVersion() throws SQLException {
        return DRIVER_VERSION;
    }

    @Override
    public int getDriverMajorVersion() {
        return DRIVER_MAJOR_VERSION;
    }

    @Override
    public int getDriverMinorVersion() {
        return DRIVER_MINOR_VERSION;
    }

    @Override
    public String getURL() throws SQLException {
        return connection.url;
    }

    @Override
    public String getUserName() throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            String user = PGProperty.USER.getOrNull(connection.info);
            return user == null || user.isEmpty() ? "postgres" : user;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean isReadOnly() throws SQLException {
        connection.lock.lock();
        try {
            return connection.isReadOnly();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public String getDatabaseProductName() throws SQLException {
        return "PostgreSQL";
    }

    @Override
    public String getDatabaseProductVersion() throws SQLException {
        connection.lock.lock();
        try {
            try {
                return connection.pq().parameterStatus("server_version");
            } catch (PqException problem) {
                throw connection.failure(problem);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getDatabaseMajorVersion() throws SQLException {
        connection.lock.lock();
        try {
            try {
                return connection.pq().serverVersion() / 10000;
            } catch (PqException problem) {
                throw connection.failure(problem);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getDatabaseMinorVersion() throws SQLException {
        connection.lock.lock();
        try {
            try {
                return connection.pq().serverVersion() % 10000;
            } catch (PqException problem) {
                throw connection.failure(problem);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getJDBCMajorVersion() throws SQLException {
        return 4;
    }

    @Override
    public int getJDBCMinorVersion() throws SQLException {
        return 2;
    }

    @Override
    public Connection getConnection() throws SQLException {
        return connection;
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        if (iface.isInstance(this)) {
            return iface.cast(this);
        }
        throw Errors.cannotUnwrap(iface);
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) throws SQLException {
        return iface.isInstance(this);
    }
}