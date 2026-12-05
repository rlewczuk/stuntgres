package org.stuntgres.jdbc;

import java.io.IOException;
import java.io.InputStream;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import java.util.Properties;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.PqCancel;
import org.stuntgres.pq.PqCluster;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqLibrary;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Runs the one-time version check between the driver and libspq in its constructor
 * (JDBC-FEATURES 13.2). A real libpq is skipped: oracle and server mode connect with
 * {@code stuntgres.test.native.prefix=PQ}, so every connection there proves the skip.
 */
abstract class ConnVersionCheck extends ConnMetaData implements BaseConnection {
    private static final String VERSION_RESOURCE = "/org/stuntgres/version.properties";

    // Set only after a successful check; a skip and a mismatch leave it false.
    private static volatile boolean checked;

    /**
     * Builds the chain node and runs the version check of JDBC-FEATURES 13.2.
     *
     * @param info the connection properties
     * @param url the connection URL
     * @throws SQLException when the connection failed or the versions do not match
     */
    ConnVersionCheck(Properties info, String url) throws SQLException {
        super(info, url);
        checkVersion();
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
        int[] driver = majorMinor(driverVersion);
        int[] library = majorMinor(libraryVersion);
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
     * Checks the driver and library versions once per process; skips a real libpq.
     *
     * @throws SQLException when the driver version is unreadable or the versions differ
     */
    private void checkVersion() throws SQLException {
        if (checked) {
            return;
        }
        if (!"SPQ".equals(PqLibrary.prefix()) || !PqLibrary.hasFeature(Feature.EXT_VERSION)) {
            return;
        }
        String driver = driverVersion();
        String library;
        try {
            library = PqCluster.version();
        } catch (PqException e) {
            // CORE 1.5 rule 6: release the session, then map; a PqException never escapes.
            List<Throwable> closings = closePq();
            SQLException mapped = failure(e);
            for (Throwable closing : closings) {
                suppress(mapped, closing);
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
        closeSession(mismatch);
        throw mismatch;
    }

    /**
     * Reads the driver version and closes the session when the jar is broken.
     *
     * @return the value of {@code version} in the packaged properties file
     * @throws SQLException when the resource is missing or unreadable
     */
    private String driverVersion() throws SQLException {
        try {
            return readDriverVersion();
        } catch (IOException e) {
            PSQLException broken = new PSQLException(
                "Cannot read " + VERSION_RESOURCE + ": " + e.getMessage(),
                PSQLState.CONNECTION_UNABLE_TO_CONNECT, e);
            closeSession(broken);
            throw broken;
        }
    }

    /**
     * Reads the {@code version} value from the packaged properties resource.
     *
     * @return the non-empty driver version
     * @throws IOException when the resource or its value is missing or unreadable
     */
    private static String readDriverVersion() throws IOException {
        Properties version = new Properties();
        try (InputStream resource =
                ConnVersionCheck.class.getResourceAsStream(VERSION_RESOURCE)) {
            if (resource == null) {
                throw new IOException("the resource is missing from the class path");
            }
            version.load(resource);
        }
        String text = version.getProperty("version");
        if (text == null || text.isBlank()) {
            throw new IOException("the version= value is missing or empty");
        }
        return text;
    }

    /**
     * Closes the cancel handle and then the pq connection, collecting failures.
     *
     * @return the close failures in the order they happened, possibly empty
     */
    private List<Throwable> closePq() {
        List<Throwable> failures = new ArrayList<>();
        PqCancel handle = cancelHandle();
        if (handle != null) {
            try {
                handle.close();
            } catch (Throwable e) {
                failures.add(e);
            }
        }
        try {
            PqConnection connection = pq();
            connection.close();
        } catch (Throwable e) {
            failures.add(e);
        }
        return failures;
    }

    /**
     * Closes the pq session and records every close failure on the primary failure.
     *
     * @param primary the failure that the caller throws
     */
    private void closeSession(Throwable primary) {
        for (Throwable closing : closePq()) {
            suppress(primary, closing);
        }
    }

    /**
     * Records a secondary failure on a primary one, never replacing the primary.
     *
     * @param primary the failure that will be thrown
     * @param secondary the failure to suppress
     */
    private static void suppress(Throwable primary, Throwable secondary) {
        if (primary != secondary) {
            try {
                primary.addSuppressed(secondary);
            } catch (Throwable ignored) {
                // Recording a secondary failure must not replace the primary.
            }
        }
    }

    /**
     * Parses the major and minor number at the start of a version text.
     *
     * @param version the version text, or null
     * @return the two numbers, or null when the text does not start with
     *         {@code <digits>.<digits>}
     */
    private static int[] majorMinor(String version) {
        if (version == null) {
            return null;
        }
        int dot = version.indexOf('.');
        if (dot <= 0) {
            return null;
        }
        for (int i = 0; i < dot; i++) {
            if (!isDigit(version.charAt(i))) {
                return null;
            }
        }
        int end = dot + 1;
        while (end < version.length() && isDigit(version.charAt(end))) {
            end++;
        }
        if (end == dot + 1) {
            return null;
        }
        try {
            int major = Integer.parseInt(version, 0, dot, 10);
            int minor = Integer.parseInt(version, dot + 1, end, 10);
            return new int[] {major, minor};
        } catch (NumberFormatException overflow) {
            return null;
        }
    }

    /**
     * Tells whether a character is an ASCII decimal digit.
     *
     * @param c the character to test
     * @return true for {@code '0'} through {@code '9'}
     */
    private static boolean isDigit(char c) {
        return c >= '0' && c <= '9';
    }
}