package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Facts about the session behind a connection. */
public abstract class ConnSession extends ConnBase {
    ConnSession(long handle) {
        super(handle);
    }

    /**
     * Returns the transaction status.
     *
     * @return a constant of {@link TransactionStatus}
     * @throws PqException kind CLOSED
     */
    public final int transactionStatus() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(transactionStatus0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns a parameter the server reports.
     *
     * @param name the parameter name, for example {@code "server_version"}
     * @return the value, or null when the server does not report that parameter
     * @throws PqException kind CLOSED or BAD_ARGUMENT
     */
    public final String parameterStatus(String name) throws PqException {
        try {
            byte[] value = (byte[]) PqLibrary.checkedNullable(
                parameterStatus0(handle(), PqText.cstring(name, "the parameter name")),
                ConnSession.class);
            return value == null ? null : PqText.decode(value, 0, value.length);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the server version number.
     *
     * @return for example 180006
     * @throws PqException kind CLOSED
     */
    public final int serverVersion() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(serverVersion0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the backend process id of the session.
     *
     * @return the id
     * @throws PqException kind CLOSED
     */
    public final int backendPid() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(backendPid0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native int transactionStatus0(long handle) throws PqException;

    private static native Object parameterStatus0(long handle, byte[] name) throws PqException;

    private static native int serverVersion0(long handle) throws PqException;

    private static native int backendPid0(long handle) throws PqException;
}
