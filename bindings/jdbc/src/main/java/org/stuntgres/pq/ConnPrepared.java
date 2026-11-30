package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Prepared statements of the session. */
public abstract class ConnPrepared extends ConnParams {
    ConnPrepared(long handle) {
        super(handle);
    }

    /**
     * Prepares a statement.
     *
     * @param name the statement name; empty for the unnamed statement
     * @param sql one statement
     * @param paramTypes parameter type OIDs, or null to let the server decide all
     * @return a COMMAND_OK result or an error result
     * @throws PqException kind CLOSED, BAD_ARGUMENT or CALL_FAILED
     */
    public final PqResult prepare(String name, String sql, int[] paramTypes) throws PqException {
        try {
            if (paramTypes != null && paramTypes.length > 65535) {
                throw new PqException(PqException.BAD_ARGUMENT,
                    "too many parameters: " + paramTypes.length + " (the limit is 65535)");
            }
            return PqLibrary.checkedRequired(prepare0(handle(),
                PqText.cstring(name, "the statement name"),
                PqText.cstring(sql, "the statement"), paramTypes));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Executes a prepared statement. Results arrive in text format.
     *
     * @param name the statement name
     * @param paramValues the bytes of each parameter; a null element is SQL NULL
     * @param paramFormats the format of each parameter (0 text, 1 binary), or null for
     *        all text
     * @return the result
     * @throws PqException kind CLOSED, BAD_ARGUMENT, TOO_LARGE or CALL_FAILED
     */
    public final PqResult execPrepared(String name, byte[][] paramValues, int[] paramFormats)
            throws PqException {
        try {
            ConnParams.checkParams(null, paramValues, paramFormats);
            return PqLibrary.checkedRequired(execPrepared0(handle(),
                PqText.cstring(name, "the statement name"), paramValues, paramFormats));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Describes a prepared statement: parameter types and result columns, no rows.
     *
     * @param name the statement name
     * @return a COMMAND_OK result with field and parameter descriptions, or an error result
     * @throws PqException kind CLOSED, BAD_ARGUMENT or CALL_FAILED
     */
    public final PqResult describePrepared(String name) throws PqException {
        try {
            return PqLibrary.checkedRequired(
                describePrepared0(handle(), PqText.cstring(name, "the statement name")));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Closes a prepared statement.
     *
     * @param name the statement name
     * @return a COMMAND_OK result (also for an unknown name) or an error result
     * @throws PqException kind UNSUPPORTED when the library lacks closePrepared
     */
    public final PqResult closePrepared(String name) throws PqException {
        try {
            PqLibrary.require(Feature.CLOSE_PREPARED);
            return PqLibrary.checkedRequired(
                closePrepared0(handle(), PqText.cstring(name, "the statement name")));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Binds a prepared statement to a portal without executing it. The caller must be
     * inside a transaction block: the portal lives until the end of the transaction.
     *
     * @param portal the portal name
     * @param statement the name of the prepared statement
     * @param paramTypes the type OID of each parameter, or null. The Bind message carries
     *        no type OIDs, so this array is not sent: only the array length, the formats
     *        and text NULs are validated; the types must match those given to the
     *        prepared statement.
     * @param paramValues the bytes of each parameter; a null element is SQL NULL
     * @param paramFormats the format of each parameter (0 text, 1 binary), or null for
     *        all text
     * @return a COMMAND_OK result or an error result
     * @throws PqException kind UNSUPPORTED when the library lacks bindPortal, CLOSED,
     *         CALL_FAILED, or BAD_ARGUMENT when there are more than 65535 parameters,
     *         the arrays differ in length, a format is neither 0 nor 1 or a text-format
     *         value contains a zero byte
     */
    public final PqResult bindPortal(String portal, String statement, int[] paramTypes,
            byte[][] paramValues, int[] paramFormats) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_BIND_PORTAL);
            ConnParams.checkParams(paramTypes, paramValues, paramFormats);
            return PqLibrary.checkedRequired(bindPortal0(handle(),
                PqText.cstring(portal, "the portal name"),
                PqText.cstring(statement, "the statement name"),
                paramTypes, paramValues, paramFormats));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Executes a portal, returning at most {@code maxRows} rows. Calling it again
     * resumes the same portal. The caller must be inside a transaction block.
     *
     * @param portal the portal name
     * @param maxRows the row limit; 0 means all remaining rows
     * @return the result; {@link PqResult#suspended()} tells whether rows remain
     * @throws PqException kind UNSUPPORTED when the library lacks executePortal,
     *         CLOSED, BAD_ARGUMENT or CALL_FAILED
     */
    public final PqResult executePortal(String portal, int maxRows) throws PqException {
        try {
            PqLibrary.require(Feature.EXT_EXECUTE_PORTAL);
            if (maxRows < 0) {
                throw new PqException(PqException.BAD_ARGUMENT,
                    "negative row limit: " + maxRows);
            }
            return PqLibrary.checkedRequired(executePortal0(handle(),
                PqText.cstring(portal, "the portal name"), maxRows));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Closes a portal.
     *
     * @param portal the portal name
     * @return a COMMAND_OK result (also for an unknown name) or an error result
     * @throws PqException kind UNSUPPORTED when the library lacks closePortal, CLOSED or
     *         CALL_FAILED
     */
    public final PqResult closePortal(String portal) throws PqException {
        try {
            PqLibrary.require(Feature.CLOSE_PORTAL);
            return PqLibrary.checkedRequired(
                closePortal0(handle(), PqText.cstring(portal, "the portal name")));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native PqResult prepare0(long handle, byte[] name, byte[] sql,
        int[] paramTypes) throws PqException;

    private static native PqResult execPrepared0(long handle, byte[] name, byte[][] paramValues,
        int[] paramFormats) throws PqException;

    private static native PqResult describePrepared0(long handle, byte[] name)
        throws PqException;

    private static native PqResult closePrepared0(long handle, byte[] name) throws PqException;

    private static native PqResult bindPortal0(long handle, byte[] portal, byte[] statement,
        int[] paramTypes, byte[][] paramValues, int[] paramFormats) throws PqException;

    private static native PqResult executePortal0(long handle, byte[] portal, int maxRows)
        throws PqException;

    private static native PqResult closePortal0(long handle, byte[] portal) throws PqException;
}
