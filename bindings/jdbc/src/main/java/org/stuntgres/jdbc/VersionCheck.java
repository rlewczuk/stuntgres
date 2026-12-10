package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.DriverVersion;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqCluster;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqLibrary;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Runs the one-time version check between the driver and libspq when a connection is
 * constructed (JDBC-FEATURES 13.2). A real libpq is skipped: oracle and server mode
 * connect with {@code stuntgres.test.native.prefix=PQ}, so every connection there proves
 * the skip.
 */
final class VersionCheck {
    // Set only after a successful check; a skip and a mismatch leave it false.
    private static volatile boolean checked;

    private VersionCheck() {
    }

    /**
     * Checks the driver and library versions once per process; skips a real libpq.
     *
     * @param conn the newly opened connection to close on failure
     * @throws SQLException when the driver version is unreadable or the versions differ
     */
    static void check(ConnCore conn) throws SQLException {
        if (checked) {
            return;
        }
        if (!"SPQ".equals(PqLibrary.prefix()) || !PqLibrary.hasFeature(Feature.EXT_VERSION)) {
            return;
        }
        String driver = DriverVersion.version();
        String library;
        try {
            library = PqCluster.version();
        } catch (PqException e) {
            // CORE 1.5 rule 6: release the session, then map; a PqException never escapes.
            List<Throwable> closings = closePq(conn);
            SQLException mapped = conn.failure(e);
            for (Throwable closing : closings) {
                Errors.suppress(mapped, closing);
            }
            throw mapped;
        }
        if (compatible(driver, library)) {
            checked = true;
            return;
        }
        PSQLException mismatch = new PSQLException(
            mismatchMessage(driver, library, PqLibrary.path()),
            PSQLState.CONNECTION_UNABLE_TO_CONNECT);
        closeSession(conn, mismatch);
        throw mismatch;
    }

    /**
     * Tells whether two version texts have the same major and minor number; the patch
     * number and any suffix are ignored (JDBC-FEATURES 13.2).
     *
     * @param driverVersion the driver version, for example {@code "0.1.0-SNAPSHOT"}
     * @param libraryVersion the library version, for example {@code "0.1.7"}
     * @return true when both parse and agree on the first two numbers
     */
    static boolean compatible(String driverVersion, String libraryVersion) {
        int[] driver = DriverVersion.majorMinor(driverVersion);
        int[] library = DriverVersion.majorMinor(libraryVersion);
        return driver != null && library != null
            && driver[0] == library[0] && driver[1] == library[1];
    }

    /**
     * Builds the text of the version mismatch error.
     *
     * @param driverVersion the driver version
     * @param libraryVersion the version the native library reports
     * @param libraryPath the path of the loaded native library
     * @return the message naming both versions, the path and the property to set
     */
    static String mismatchMessage(String driverVersion, String libraryVersion,
            String libraryPath) {
        return "Version mismatch: the JDBC driver version is " + driverVersion
            + ", the native library at " + libraryPath + " reports version " + libraryVersion
            + ". The driver and the library must have the same major and minor version; "
            + "set the system property stuntgres.native.dir to a directory whose libspq.so "
            + "matches the driver.";
    }

    /**
     * Closes the cancel handle and then the pq connection, collecting failures.
     *
     * @param conn the connection whose native handles should be closed
     * @return the close failures in the order they happened, possibly empty
     */
    private static List<Throwable> closePq(ConnCore conn) {
        List<Throwable> failures = new ArrayList<>();
        PqCancel handle = conn.cancelHandle();
        if (handle != null) {
            try {
                handle.close();
            } catch (Throwable e) {
                failures.add(e);
            }
        }
        try {
            PqConnection connection = conn.pq();
            connection.close();
        } catch (Throwable e) {
            failures.add(e);
        }
        return failures;
    }

    /**
     * Closes the pq session and records every close failure on the primary failure.
     *
     * @param conn the connection to close
     * @param primary the failure that the caller throws
     */
    private static void closeSession(ConnCore conn, Throwable primary) {
        for (Throwable closing : closePq(conn)) {
            Errors.suppress(primary, closing);
        }
    }
}
