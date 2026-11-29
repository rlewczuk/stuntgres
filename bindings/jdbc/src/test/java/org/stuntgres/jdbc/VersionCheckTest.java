package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

/**
 * Unit tests for the version comparison of JDBC-FEATURES 13.2.
 *
 * <p>The skip for a real libpq is documented here and not tested: the oracle and server
 * runs connect with {@code stuntgres.test.native.prefix=PQ}, so every connection passes
 * through the constructor and proves that branch. A unit test cannot and should not load
 * a native library.
 */
@UnitTest
class VersionCheckTest {
    @Test
    void compatibleForSameMajorAndMinor() {
        assertTrue(ConnVersionCheck.compatible("0.1.0", "0.1.0"), "0.1.0/0.1.0");
        assertTrue(ConnVersionCheck.compatible("0.1.0", "0.1.7"), "0.1.0/0.1.7");
        assertTrue(ConnVersionCheck.compatible("0.1.0-SNAPSHOT", "0.1.2"),
                "0.1.0-SNAPSHOT/0.1.2");
    }

    @Test
    void incompatibleForDifferentMajorOrMinor() {
        assertFalse(ConnVersionCheck.compatible("0.1.0", "0.2.0"), "0.1.0/0.2.0");
        assertFalse(ConnVersionCheck.compatible("0.1.0", "1.1.0"), "0.1.0/1.1.0");
        assertFalse(ConnVersionCheck.compatible("0.1.0", ""), "0.1.0/");
        assertFalse(ConnVersionCheck.compatible("0.1.0", "x"), "0.1.0/x");
    }

    @Test
    void mismatchMessageNamesBothVersionsPathAndProperty() {
        String message = ConnVersionCheck.mismatchMessage("0.1.0", "0.2.0",
                "/opt/stuntgres/libspq.so");
        assertTrue(message.contains("0.1.0"), message);
        assertTrue(message.contains("0.2.0"), message);
        assertTrue(message.contains("/opt/stuntgres/libspq.so"), message);
        assertTrue(message.contains("stuntgres.native.dir"), message);
    }
}