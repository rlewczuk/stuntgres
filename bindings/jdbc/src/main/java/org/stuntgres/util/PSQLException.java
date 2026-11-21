package org.stuntgres.util;

import java.sql.SQLException;

/** A driver exception with an optional immutable server diagnostic snapshot. */
public class PSQLException extends SQLException {
    private static final long serialVersionUID = 1L;

    private final ServerErrorMessage serverError;

    /**
     * Creates an exception raised by the driver itself.
     *
     * @param msg the message
     * @param state the SQLState, or null for none
     */
    public PSQLException(String msg, PSQLState state) {
        super(msg, state == null ? null : state.getState());
        serverError = null;
    }

    /**
     * Creates an exception raised by the driver itself with a cause.
     *
     * @param msg the message
     * @param state the SQLState, or null for none
     * @param cause the cause, or null
     */
    public PSQLException(String msg, PSQLState state, Throwable cause) {
        super(msg, state == null ? null : state.getState(), cause);
        serverError = null;
    }

    /**
     * Creates an exception with the complete server diagnostic message.
     *
     * @param serverError the server error snapshot
     */
    public PSQLException(ServerErrorMessage serverError) {
        this(serverError, true);
    }

    /**
     * Creates an exception with either the full or primary-only server message.
     *
     * @param serverError the server error snapshot
     * @param detail whether to include diagnostic detail lines
     */
    public PSQLException(ServerErrorMessage serverError, boolean detail) {
        super(detail ? serverError.toString() : serverError.getNonSensitiveErrorMessage(),
                serverError.getSQLState());
        this.serverError = serverError;
    }

    /** Returns the server snapshot, or null for an exception raised by the driver itself. */
    public ServerErrorMessage getServerErrorMessage() {
        return serverError;
    }
}
