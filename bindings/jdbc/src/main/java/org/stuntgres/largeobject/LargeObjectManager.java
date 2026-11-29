package org.stuntgres.largeobject;

import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Creates, opens and removes PostgreSQL large objects for one connection. Every call
 * runs one prepared {@code pg_catalog} statement in the connection's current
 * transaction; the manager holds no state of its own and does not make a sequence of
 * calls atomic.
 */
public class LargeObjectManager {
    /** Opens the object for writing only. */
    public static final int WRITE = 0x00020000;
    /** Opens the object for reading only. */
    public static final int READ = 0x00040000;
    /** Opens the object for reading and writing. */
    public static final int READWRITE = READ | WRITE;

    private static final String SQL_CREATE = "SELECT pg_catalog.lo_creat(?)";
    private static final String SQL_UNLINK = "SELECT pg_catalog.lo_unlink(?::oid)";
    private static final String AUTOCOMMIT_REFUSED =
            "Large Objects may not be used in auto-commit mode.";

    private final BaseConnection connection;

    /**
     * Creates the manager for a connection.
     *
     * @param connection the connection large objects live in
     * @throws SQLException with SQLState 08003 when the connection is closed
     */
    public LargeObjectManager(BaseConnection connection) throws SQLException {
        if (connection.isClosed()) {
            throw new PSQLException("This connection has been closed.",
                    PSQLState.CONNECTION_DOES_NOT_EXIST);
        }
        this.connection = connection;
    }

    /**
     * Opens a large object for reading and writing.
     *
     * @param oid the object identifier
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     * @deprecated use {@link #open(long)}
     */
    @Deprecated
    public LargeObject open(int oid) throws SQLException {
        return open(Integer.toUnsignedLong(oid));
    }

    /**
     * Opens a large object for reading and writing.
     *
     * @param oid the object identifier
     * @param commitOnClose whether closing the handle commits the transaction
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public LargeObject open(int oid, boolean commitOnClose) throws SQLException {
        return open(Integer.toUnsignedLong(oid), commitOnClose);
    }

    /**
     * Opens a large object for reading and writing.
     *
     * @param oid the object identifier
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public LargeObject open(long oid) throws SQLException {
        return open(oid, READWRITE, false);
    }

    /**
     * Opens a large object for reading and writing.
     *
     * @param oid the object identifier
     * @param commitOnClose whether closing the handle commits the transaction
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public LargeObject open(long oid, boolean commitOnClose) throws SQLException {
        return open(oid, READWRITE, commitOnClose);
    }

    /**
     * Opens a large object with the given mode.
     *
     * @param oid the object identifier
     * @param mode {@link #READ}, {@link #WRITE} or {@link #READWRITE}
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     * @deprecated use {@link #open(long, int)}
     */
    @Deprecated
    public LargeObject open(int oid, int mode) throws SQLException {
        return open(Integer.toUnsignedLong(oid), mode, false);
    }

    /**
     * Opens a large object with the given mode.
     *
     * @param oid the object identifier
     * @param mode {@link #READ}, {@link #WRITE} or {@link #READWRITE}
     * @param commitOnClose whether closing the handle commits the transaction
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public LargeObject open(int oid, int mode, boolean commitOnClose) throws SQLException {
        return open(Integer.toUnsignedLong(oid), mode, commitOnClose);
    }

    /**
     * Opens a large object with the given mode.
     *
     * @param oid the object identifier
     * @param mode {@link #READ}, {@link #WRITE} or {@link #READWRITE}
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public LargeObject open(long oid, int mode) throws SQLException {
        return open(oid, mode, false);
    }

    /**
     * Opens a large object with the given mode and commit behavior.
     *
     * @param oid the object identifier
     * @param mode {@link #READ}, {@link #WRITE} or {@link #READWRITE}
     * @param commitOnClose whether closing the handle commits the transaction
     * @return a handle to the object
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public LargeObject open(long oid, int mode, boolean commitOnClose) throws SQLException {
        checkAutocommit();
        return new LargeObject(connection, oid, mode, commitOnClose);
    }

    /**
     * Creates a large object and returns its identifier.
     *
     * @return the new object identifier
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     * @deprecated use {@link #createLO()}
     */
    @Deprecated
    public int create() throws SQLException {
        return (int) createLO();
    }

    /**
     * Creates a large object with the given mode and returns its identifier.
     *
     * @param mode {@link #READ}, {@link #WRITE} or {@link #READWRITE}
     * @return the new object identifier
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     * @deprecated use {@link #createLO(int)}
     */
    @Deprecated
    public int create(int mode) throws SQLException {
        return (int) createLO(mode);
    }

    /**
     * Creates a large object for reading and writing.
     *
     * @return the new object identifier
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public long createLO() throws SQLException {
        return createLO(READWRITE);
    }

    /**
     * Creates a large object with the given mode.
     *
     * @param mode {@link #READ}, {@link #WRITE} or {@link #READWRITE}
     * @return the new object identifier
     * @throws SQLException with SQLState 25P01 in auto-commit mode, 08003 when the
     *         connection is closed, or the server's error
     */
    public long createLO(int mode) throws SQLException {
        checkAutocommit();
        return createLargeObject(mode);
    }

    /**
     * Deletes a large object.
     *
     * @param oid the object identifier
     * @throws SQLException with SQLState 08003 when the connection is closed, or the
     *         server's error (42704 when the object does not exist)
     */
    public void delete(long oid) throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(SQL_UNLINK)) {
            statement.setLong(1, oid);
            try (ResultSet result = statement.executeQuery()) {
                result.next();
            }
        }
    }

    /**
     * Deletes a large object.
     *
     * @param oid the object identifier
     * @throws SQLException with SQLState 08003 when the connection is closed, or the
     *         server's error (42704 when the object does not exist)
     * @deprecated use {@link #delete(long)}
     */
    @Deprecated
    public void delete(int oid) throws SQLException {
        delete(Integer.toUnsignedLong(oid));
    }

    /**
     * Deletes a large object.
     *
     * @param oid the object identifier
     * @throws SQLException with SQLState 08003 when the connection is closed, or the
     *         server's error (42704 when the object does not exist)
     */
    public void unlink(long oid) throws SQLException {
        delete(oid);
    }

    /**
     * Deletes a large object.
     *
     * @param oid the object identifier
     * @throws SQLException with SQLState 08003 when the connection is closed, or the
     *         server's error (42704 when the object does not exist)
     * @deprecated use {@link #unlink(long)}
     */
    @Deprecated
    public void unlink(int oid) throws SQLException {
        delete(Integer.toUnsignedLong(oid));
    }

    private void checkAutocommit() throws SQLException {
        if (connection.getAutoCommit()) {
            throw new PSQLException(AUTOCOMMIT_REFUSED, PSQLState.NO_ACTIVE_SQL_TRANSACTION);
        }
    }

    private long createLargeObject(int mode) throws SQLException {
        try (PreparedStatement statement = connection.prepareStatement(SQL_CREATE)) {
            statement.setInt(1, mode);
            try (ResultSet result = statement.executeQuery()) {
                result.next();
                return result.getLong(1);
            }
        }
    }
}
