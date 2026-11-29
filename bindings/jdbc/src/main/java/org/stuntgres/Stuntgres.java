package org.stuntgres;

import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import org.stuntgres.pq.PqCluster;
import org.stuntgres.pq.PqException;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Native cluster control: the version of the loaded libspq, and forgetting a cluster
 * with everything in it. Native mode only; with a real libpq behind the shim every
 * method raises {@link SQLFeatureNotSupportedException} with SQLState {@code 0A000}.
 */
public final class Stuntgres {
    private static final int DEFAULT_PORT = 5432;
    private static final String BAD_CLUSTER =
            "The cluster name must not be null or empty.";
    private static final String BAD_PORT = "The cluster port is out of range: ";

    private Stuntgres() {
    }

    /**
     * Returns the version of the loaded libspq.
     *
     * @return the version, for example {@code "0.1.0"}
     * @throws SQLException when the loaded library is not libspq ({@code 0A000}), no
     *         native library is loaded ({@code 08001}) or another failure occurs
     *         ({@code 99999})
     */
    public static String nativeVersion() throws SQLException {
        try {
            return PqCluster.version();
        } catch (PqException e) {
            throw failure(e);
        }
    }

    /**
     * Forgets the cluster with everything in it, on port 5432.
     *
     * @param cluster the cluster name
     * @throws SQLException when the name is null or empty ({@code 22023}); see
     *         {@link #dropCluster(String, int)} for the other failures
     */
    public static void dropCluster(String cluster) throws SQLException {
        dropCluster(cluster, DEFAULT_PORT);
    }

    /**
     * Forgets the cluster with everything in it; the next connection gets a new empty
     * cluster. An unknown cluster counts as dropped; a drop fails while the cluster has
     * open connections.
     *
     * @param cluster the cluster name
     * @param port the port part of the cluster name, 1 to 65535
     * @throws SQLException when the name is null or empty or the port is out of range
     *         ({@code 22023}), the cluster has open connections ({@code 55006}), the
     *         loaded library is not libspq ({@code 0A000}), the library cannot be
     *         loaded ({@code 08001}) or another failure occurs ({@code 99999})
     */
    public static void dropCluster(String cluster, int port) throws SQLException {
        if (cluster == null || cluster.isEmpty()) {
            throw new PSQLException(BAD_CLUSTER, PSQLState.INVALID_PARAMETER_VALUE);
        }
        if (port < 1 || port > 65535) {
            throw new PSQLException(BAD_PORT + port + ".",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
        try {
            PqCluster.drop(cluster, Integer.toString(port));
        } catch (PqException e) {
            throw dropFailure(e);
        }
    }

    private static SQLException dropFailure(PqException e) {
        if (e.kind() == PqException.CALL_FAILED) {
            return new PSQLException(e.getMessage(), PSQLState.OBJECT_IN_USE, e);
        }
        return failure(e);
    }

    private static SQLException failure(PqException e) {
        switch (e.kind()) {
            case PqException.UNSUPPORTED:
                return new SQLFeatureNotSupportedException(e.getMessage(),
                        PSQLState.NOT_IMPLEMENTED.getState(), e);
            case PqException.BAD_ARGUMENT:
                return new PSQLException(e.getMessage(),
                        PSQLState.INVALID_PARAMETER_VALUE, e);
            case PqException.NOT_LOADED:
            case PqException.LOAD_FAILED:
            case PqException.UNSUPPORTED_PLATFORM:
                return new PSQLException(e.getMessage(),
                        PSQLState.CONNECTION_UNABLE_TO_CONNECT, e);
            default:
                return new PSQLException(e.getMessage(), PSQLState.UNEXPECTED_ERROR, e);
        }
    }
}