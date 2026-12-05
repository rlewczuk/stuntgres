package org.stuntgres.jdbc;

import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.List;
import org.stuntgres.PGProperty;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The catalog queries of the metadata answers and the facts they share: the statement
 * helper, the in-memory result builder, the catalog filter, the hideUnprivilegedObjects
 * property and the two server limits read on first use. Callers hold the connection lock,
 * except for {@link #hideUnprivileged()}, which reads a final field.
 */
final class DbmdQueries {
    private static final String MAX_NAME_LENGTH_SQL =
            "SELECT t.typlen - 1 FROM pg_catalog.pg_type AS t"
                    + " JOIN pg_catalog.pg_namespace AS n ON n.oid = t.typnamespace"
                    + " WHERE n.nspname = ? AND t.typname = ?";

    private static final String MAX_INDEX_KEYS_SQL =
            "SELECT s.setting FROM pg_catalog.pg_settings AS s"
                    + " WHERE s.name = ?";

    private final PgConnection connection;
    private final boolean hideUnprivileged;
    private int maxNameLength; // 0 = not read yet; the real answers are positive
    private int maxIndexKeys;

    DbmdQueries(PgConnection connection) {
        this.connection = connection;
        hideUnprivileged = PGProperty.HIDE_UNPRIVILEGED_OBJECTS.getBoolean(connection.info);
    }

    ResultSet query(String sql, String... parameters) throws SQLException {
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

    ResultSet memory(String[] names, int[] typeOids, List<String[]> rows)
            throws SQLException {
        return new PgResultSet(null, connection, new MemoryResultData(names, typeOids, rows),
                ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_READ_ONLY,
                connection.getHoldability(), 0, 0);
    }

    boolean otherCatalog(String catalog) throws SQLException {
        return catalog != null && !catalog.equals(connection.getCatalog());
    }

    boolean hideUnprivileged() {
        return hideUnprivileged;
    }

    int maxNameLength() throws SQLException {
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

    int maxIndexKeys() throws SQLException {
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
}
