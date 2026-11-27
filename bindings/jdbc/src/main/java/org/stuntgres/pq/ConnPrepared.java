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

    private static native PqResult prepare0(long handle, byte[] name, byte[] sql,
        int[] paramTypes) throws PqException;

    private static native PqResult execPrepared0(long handle, byte[] name, byte[][] paramValues,
        int[] paramFormats) throws PqException;

    private static native PqResult describePrepared0(long handle, byte[] name)
        throws PqException;

    private static native PqResult closePrepared0(long handle, byte[] name) throws PqException;
}
