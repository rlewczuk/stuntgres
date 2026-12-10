package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLWarning;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqNotice;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;
import org.stuntgres.util.PSQLWarning;
import org.stuntgres.util.ServerErrorMessage;

/** Maps pq facts and client failures without owning connection or JDBC chain state. */
final class Errors {
    private Errors() {
    }

    static PSQLException server(PqResult result, boolean detail) {
        if (result.sqlState() == null) {
            return new PSQLException(result.errorMessage(), PSQLState.CONNECTION_FAILURE);
        }
        return new PSQLException(new ServerErrorMessage(result::errorField), detail);
    }

    static SQLWarning warning(PqNotice notice) {
        return new PSQLWarning(new ServerErrorMessage(notice::field));
    }

    static SQLException pq(PqException e) {
        SQLException failure = switch (e.kind()) {
            case PqException.NOT_LOADED, PqException.LOAD_FAILED,
                    PqException.UNSUPPORTED_PLATFORM ->
                new PSQLException(e.getMessage(), PSQLState.CONNECTION_UNABLE_TO_CONNECT);
            case PqException.OUT_OF_MEMORY, PqException.TOO_LARGE ->
                new PSQLException(e.getMessage(), PSQLState.OUT_OF_MEMORY);
            case PqException.CLOSED ->
                new PSQLException(e.getMessage(), PSQLState.CONNECTION_DOES_NOT_EXIST);
            case PqException.BAD_ARGUMENT ->
                new PSQLException(e.getMessage(), PSQLState.INVALID_PARAMETER_VALUE);
            case PqException.CALL_FAILED ->
                new PSQLException(e.getMessage(), PSQLState.CONNECTION_FAILURE);
            case PqException.CONNECT_FAILED -> connectFailure(e.getMessage());
            case PqException.UNSUPPORTED ->
                new SQLFeatureNotSupportedException(
                        e.getMessage(), PSQLState.NOT_IMPLEMENTED.getState());
            default -> throw new AssertionError(e.kind());
        };
        failure.initCause(e);
        return failure;
    }

    static PSQLException connectFailure(String libraryText) {
        PSQLState state = PSQLState.CONNECTION_UNABLE_TO_CONNECT;
        if (libraryText.contains("FATAL:")) {
            state = PSQLState.CONNECTION_REJECTED;
            if (libraryText.contains("database \"") && libraryText.contains("does not exist")) {
                state = PSQLState.INVALID_CATALOG_NAME;
            } else if (libraryText.contains("password authentication failed")) {
                state = PSQLState.INVALID_PASSWORD;
            } else if ((libraryText.contains("role \"") && libraryText.contains("does not exist"))
                    || libraryText.contains("is not permitted to log in")) {
                state = PSQLState.INVALID_AUTHORIZATION_SPECIFICATION;
            } else if (libraryText.contains("invalid value for parameter")) {
                state = PSQLState.INVALID_PARAMETER_VALUE;
            }
        }
        return new PSQLException(libraryText, state);
    }

    static PSQLException closedConnection() {
        return new PSQLException("This connection has been closed.",
                PSQLState.CONNECTION_DOES_NOT_EXIST);
    }

    static PSQLException closedStatement() {
        return new PSQLException("This statement has been closed.", PSQLState.OBJECT_NOT_IN_STATE);
    }

    static PSQLException closedResultSet() {
        return new PSQLException("This ResultSet is closed.", PSQLState.OBJECT_NOT_IN_STATE);
    }

    static SQLFeatureNotSupportedException notImplemented(Class<?> type, String method) {
        return new SQLFeatureNotSupportedException(
                "Method " + type.getName() + "." + method + " is not yet implemented.",
                PSQLState.NOT_IMPLEMENTED.getState());
    }

    static PSQLException columnIndex(int index, int count) {
        return new PSQLException("The column index is out of range: " + index
                + ", number of columns: " + count + ".", PSQLState.INVALID_PARAMETER_VALUE);
    }

    static PSQLException parameterIndex(int index, int count) {
        return new PSQLException("The parameter index is out of range: " + index
                + ", number of parameters: " + count + ".", PSQLState.INVALID_PARAMETER_VALUE);
    }

    static PSQLException invalidValue(String what, Object value) {
        return new PSQLException("Invalid value for " + what + ": " + value + ".",
                PSQLState.INVALID_PARAMETER_VALUE);
    }

    static PSQLException unsupportedColumnIndexes() {
        return new PSQLException("Returning generated keys by column index is not supported.",
                PSQLState.NOT_IMPLEMENTED);
    }

    static SQLException cannotUnwrap(Class<?> iface) {
        return new SQLException("Cannot unwrap to " + iface.getName());
    }

    static void suppress(Throwable primary, Throwable secondary) {
        if (primary != secondary) {
            try {
                primary.addSuppressed(secondary);
            } catch (Throwable ignored) {
                // Recording a secondary failure must not replace the primary.
            }
        }
    }
}
