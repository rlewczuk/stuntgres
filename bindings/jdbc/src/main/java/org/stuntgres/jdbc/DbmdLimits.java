package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Locale;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * The metadata chain's limit answers: the driver's constant maxima, the server's name
 * length and index key count, and the session's default transaction isolation level.
 * Computed answers run under the connection lock; literal answers take no lock.
 */
abstract class DbmdLimits extends DbmdTxnFeatures {
    private static final String DEFAULT_ISOLATION_SQL =
            "SELECT s.setting FROM pg_catalog.pg_settings AS s WHERE s.name = ?";

    DbmdLimits(PgConnection connection) {
        super(connection);
    }

    @Override
    public int getMaxBinaryLiteralLength() {
        return 0;
    }

    @Override
    public int getMaxCharLiteralLength() {
        return 0;
    }

    @Override
    public int getMaxColumnsInGroupBy() {
        return 0;
    }

    @Override
    public int getMaxColumnsInOrderBy() {
        return 0;
    }

    @Override
    public int getMaxColumnsInSelect() {
        return 0;
    }

    @Override
    public int getMaxColumnsInTable() {
        return 1600;
    }

    @Override
    public int getMaxConnections() {
        return 8192;
    }

    @Override
    public int getMaxIndexLength() {
        return 0;
    }

    @Override
    public int getMaxRowSize() {
        return 1073741824;
    }

    @Override
    public boolean doesMaxRowSizeIncludeBlobs() {
        return false;
    }

    @Override
    public int getMaxStatementLength() {
        return 0;
    }

    @Override
    public int getMaxStatements() {
        return 0;
    }

    @Override
    public int getMaxTablesInSelect() {
        return 0;
    }

    private int nameLength() throws SQLException {
        connection.lock.lock();
        try {
            return maxNameLength();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getMaxColumnNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxCursorNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxSchemaNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxProcedureNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxCatalogNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxTableNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxUserNameLength() throws SQLException {
        return nameLength();
    }

    @Override
    public int getMaxColumnsInIndex() throws SQLException {
        connection.lock.lock();
        try {
            return maxIndexKeys();
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getDefaultTransactionIsolation() throws SQLException {
        connection.lock.lock();
        try (ResultSet rows = query(DEFAULT_ISOLATION_SQL, "default_transaction_isolation")) {
            if (!rows.next()) {
                throw new PSQLException(
                        "No default_transaction_isolation setting was found.",
                        PSQLState.UNEXPECTED_ERROR);
            }
            String setting = rows.getString(1);
            if (setting == null) {
                throw new PSQLException(
                        "The default_transaction_isolation setting is null.",
                        PSQLState.UNEXPECTED_ERROR);
            }
            switch (setting.toLowerCase(Locale.ROOT)) {
                case "read uncommitted":
                    return Connection.TRANSACTION_READ_UNCOMMITTED;
                case "repeatable read":
                    return Connection.TRANSACTION_REPEATABLE_READ;
                case "serializable":
                    return Connection.TRANSACTION_SERIALIZABLE;
                default:
                    return Connection.TRANSACTION_READ_COMMITTED;
            }
        } finally {
            connection.lock.unlock();
        }
    }
}