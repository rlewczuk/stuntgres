package org.stuntgres.util;

import java.sql.SQLWarning;

/** A JDBC warning retaining the server notice's immutable diagnostic snapshot. */
public class PSQLWarning extends SQLWarning {
    private static final long serialVersionUID = 1L;

    private final ServerErrorMessage serverError;

    /**
     * Creates a warning with the notice's primary message and SQLState.
     *
     * @param err the server notice snapshot
     */
    public PSQLWarning(ServerErrorMessage err) {
        super(err.getMessage(), err.getSQLState());
        serverError = err;
    }

    /** Returns only the notice's primary message. */
    @Override
    public String getMessage() {
        return serverError.getMessage();
    }

    /** Returns the original immutable server notice snapshot. */
    public ServerErrorMessage getServerErrorMessage() {
        return serverError;
    }
}
