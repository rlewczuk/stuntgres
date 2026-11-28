package org.stuntgres;

import java.sql.Array;
import java.sql.SQLException;
import java.util.Map;
import org.stuntgres.jdbc.AutoSave;
import org.stuntgres.jdbc.PreferQueryMode;
import org.stuntgres.util.PGobject;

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
}