package org.stuntgres;

import java.sql.Array;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.util.Map;
import org.stuntgres.copy.CopyManager;
import org.stuntgres.jdbc.AutoSave;
import org.stuntgres.jdbc.PreferQueryMode;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.util.PGobject;
import org.stuntgres.util.PSQLState;

/** Stuntgres extensions of a JDBC connection; the driver's connections implement it. */
public interface PGConnection {
    /**
     * Creates an array from any Java array, including primitive arrays.
     *
     * @param typeName the element type name
     * @param elements any Java array or null
     * @return the array
     * @throws SQLException when the name is unknown ({@code 42602}) or the connection is
     *         closed ({@code 08003})
     */
    Array createArrayOf(String typeName, Object elements) throws SQLException;

    /**
     * Registers a {@link PGobject} subclass for a type name.
     *
     * @param type the type name
     * @param klass the subclass
     * @throws SQLException when the connection is closed
     */
    void addDataType(String type, Class<? extends PGobject> klass) throws SQLException;

    /**
     * Registers a type by the class name of its {@link PGobject} subclass.
     *
     * @param type the type name
     * @param className the class name
     * @throws RuntimeException when the class cannot be loaded or is not a
     *         {@link PGobject} subclass
     * @deprecated use {@link #addDataType(String, Class)}
     */
    @Deprecated
    void addDataType(String type, String className);

    /**
     * Returns the session's backend process id; cached at connect, so it remains
     * available after close.
     *
     * @return the backend process id
     */
    int getBackendPID();

    /**
     * Asks the server to cancel the running command; nothing happens when idle or
     * after close.
     *
     * @throws SQLException when the request fails
     */
    void cancelQuery() throws SQLException;

    /**
     * Returns the identifier quoted as an SQL identifier, e.g. {@code "a""b"}.
     *
     * @param identifier the identifier
     * @return the quoted identifier
     * @throws SQLException when escaping fails or the connection is closed
     */
    String escapeIdentifier(String identifier) throws SQLException;

    /**
     * Returns the text quoted as an SQL string literal, e.g. {@code 'it''s'}.
     *
     * @param literal the text
     * @return the quoted literal
     * @throws SQLException when escaping fails or the connection is closed
     */
    String escapeLiteral(String literal) throws SQLException;

    /**
     * Returns the parsed {@code preferQueryMode} property; {@code EXTENDED} for an
     * absent or unknown value.
     *
     * @return the query mode
     */
    PreferQueryMode getPreferQueryMode();

    /** Returns the connection's autosave policy. */
    AutoSave getAutosave();

    /** Stores the connection's autosave policy. */
    void setAutosave(AutoSave autoSave);

    /** Returns the prepared-statement threshold. */
    int getPrepareThreshold();

    /** Stores the prepared-statement threshold; it has no other effect. */
    void setPrepareThreshold(int threshold);

    /** Returns the default fetch size, the initial {@code getFetchSize()} of new statements. */
    int getDefaultFetchSize();

    /**
     * Stores the default fetch size, the initial {@code getFetchSize()} of new
     * statements.
     *
     * @param fetchSize the size
     * @throws SQLException when the size is negative ({@code 22023})
     */
    void setDefaultFetchSize(int fetchSize) throws SQLException;

    /**
     * Returns the query timeout for statements created from this connection afterwards, in
     * seconds; zero means that no client timer is scheduled.
     *
     * @return the timeout in seconds
     */
    int getQueryTimeout();

    /**
     * Sets the query timeout for statements created from this connection afterwards;
     * existing statements keep their timeout. Zero disables the client timer.
     *
     * @param seconds the timeout in seconds
     * @throws SQLException when {@code seconds} is negative ({@code 22023})
     */
    void setQueryTimeout(int seconds) throws SQLException;

    /** Returns the adaptive-fetch flag. */
    boolean getAdaptiveFetch();

    /** Stores the adaptive-fetch flag; it has no other effect. */
    void setAdaptiveFetch(boolean adaptiveFetch);

    /**
     * Returns an unmodifiable snapshot of the parameter statuses LIBSPQ 5.2 lists; the
     * last complete snapshot remains after close.
     *
     * @return the snapshot
     */
    Map<String, String> getParameterStatuses();

    /**
     * Returns one parameter's value by exact name, or null when the name is not
     * reported; never throws.
     *
     * @param parameterName the exact parameter name
     * @return the value, or null
     */
    String getParameterStatus(String parameterName);

    /**
     * Returns this connection when it is an instance of the requested interface.
     *
     * @param iface the requested interface
     * @return this connection
     * @throws SQLException when the connection is not an instance of the interface
     */
    <T> T unwrap(Class<T> iface) throws SQLException;

    /**
     * Returns whether this connection is an instance of the requested interface.
     *
     * @param iface the requested interface
     * @return true when it is
     */
    boolean isWrapperFor(Class<?> iface) throws SQLException;

    /**
     * Returns the notifications received since the last call, without waiting.
     *
     * @return the notifications in arrival order; an empty array when none arrived
     * @throws SQLException when the connection is closed or a copy is in progress
     */
    PGNotification[] getNotifications() throws SQLException;

    /**
     * Returns the notifications received, waiting as the timeout asks.
     *
     * @param timeoutMillis the longest wait in milliseconds; zero waits until one
     *        arrives, a negative value does not wait
     * @return the notifications in arrival order; an empty array when the wait ended
     *         without one
     * @throws SQLException when the connection is closed or a copy is in progress
     */
    PGNotification[] getNotifications(int timeoutMillis) throws SQLException;

    /**
     * Returns the COPY API of this connection.
     *
     * @return a new manager for this connection
     * @throws SQLException when a manager cannot be created
     */
    CopyManager getCopyAPI() throws SQLException;

    /**
     * Returns the large-object API of this connection.
     *
     * @return the large-object manager of this connection, created on the first call
     * @throws SQLException when the connection is closed
     */
    LargeObjectManager getLargeObjectAPI() throws SQLException;

    /**
     * Removes all persistent objects and data of the connected database; the cluster,
     * its roles, the other databases and this connection stay.
     *
     * @throws SQLException when the connection is closed, a copy is in progress or a
     *         transaction is open
     */
    void resetDatabase() throws SQLException;

    /**
     * Returns the connected database in the engine's native dump format.
     *
     * @return the dump
     * @throws SQLException when the connection is closed, a copy is in progress or a
     *         transaction is open
     */
    byte[] dump() throws SQLException;

    /**
     * Replaces the connected database with a dump.
     *
     * @param dump the dump, not null
     * @throws SQLException when the dump is null, the connection is closed, a copy is
     *         in progress or a transaction is open
     */
    void restore(byte[] dump) throws SQLException;

    /**
     * Rejects a password change: nothing is authenticated in-process.
     *
     * @param user the database user
     * @param newPassword the new password; unused, as nothing is changed
     * @param encryptionType the encryption type, or null for the server default
     * @throws SQLException always, as a {@link SQLFeatureNotSupportedException} with
     *         SQLState {@code 0A000}
     */
    default void alterUserPassword(String user, char[] newPassword, String encryptionType)
            throws SQLException {
        throw new SQLFeatureNotSupportedException(
                "Changing a password is not supported: nothing is authenticated in-process.",
                PSQLState.NOT_IMPLEMENTED.getState());
    }
}