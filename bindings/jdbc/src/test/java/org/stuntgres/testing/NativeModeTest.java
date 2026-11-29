package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;
import org.stuntgres.pq.ConnStatus;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.Feature;
import org.stuntgres.pq.NativeLoader;
import org.stuntgres.pq.PqCluster;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqLibrary;
import org.stuntgres.pq.PqResult;

@DatabaseTest
@NativeOnly
class NativeModeTest {
    @Test
    void nativeModeLoadsLibspq() throws PqException {
        NativeLoader.ensureLoaded();
        assertEquals("SPQ", PqLibrary.prefix());
        int[] features = {
            Feature.CLOSE_PREPARED, Feature.CLOSE_PORTAL, Feature.SOCKET_POLL,
            Feature.CURRENT_TIME_USEC, Feature.CHUNKED_ROWS, Feature.EXT_VERSION,
            Feature.EXT_CLUSTER_DROP, Feature.EXT_RESET, Feature.EXT_DUMP, Feature.EXT_RESTORE,
            Feature.EXT_BIND_PORTAL, Feature.EXT_EXECUTE_PORTAL, Feature.EXT_RESULT_SUSPENDED,
        };
        for (int feature : features) {
            assertTrue(PqLibrary.hasFeature(feature), () -> "missing SPQ" + Feature.name(feature));
        }
        assertEquals("0.1.0", PqCluster.version());
    }

    @Test
    void theClassHasItsOwnCluster(TestDatabase db) throws PqException {
        assertTrue(db.host().matches("c\\d{5}"), () -> "unexpected cluster host: " + db.host());
        assertEquals(5432, db.port());
        assertEquals("test", db.name());
        try (PqConnection connection = PqConnection.connect(db.conninfo())) {
            assertEquals(ConnStatus.OK, connection.status());
            assertEquals("UTF8", connection.parameterStatus("server_encoding"));
        }
    }

    @Test
    void clustersShareNothing(TestDatabase db) throws PqException {
        String query = "SELECT count(*) FROM pg_class WHERE relname = 'native_mode_isolation'";
        try (PqConnection source = PqConnection.connect(db.conninfo())) {
            PqResult created = source.exec("CREATE TABLE native_mode_isolation (n int4)");
            assertEquals(ExecStatus.COMMAND_OK, created.status(),
                () -> "source CREATE TABLE: " + diagnostics(created));
            PqResult count = source.exec(query);
            assertEquals(ExecStatus.TUPLES_OK, count.status(),
                () -> "source catalog query: " + diagnostics(count));
            assertEquals(1, count.rowCount(), "source row count");
            assertEquals(1, count.columnCount(), "source column count");
            assertFalse(count.isNull(0, 0), "source count is NULL");
            assertEquals("1", count.string(0, 0), "source relation count");
        }
        TestDatabase peer = peerOf(db);
        try {
            try (PqConnection connection = PqConnection.connect(peer.conninfo())) {
                PqResult count = connection.exec(query);
                assertEquals(ExecStatus.TUPLES_OK, count.status(),
                    () -> "peer catalog query: " + diagnostics(count));
                assertEquals(1, count.rowCount(), "peer row count");
                assertEquals(1, count.columnCount(), "peer column count");
                assertFalse(count.isNull(0, 0), "peer count is NULL");
                assertEquals("0", count.string(0, 0), "peer relation count");
            }
        } finally {
            PqCluster.drop(peer.host(), "5432");
        }
    }

    @Test
    void dropFailsWhileConnected(TestDatabase db) throws PqException {
        TestDatabase peer = peerOf(db);
        try {
            try (PqConnection connection = PqConnection.connect(peer.conninfo())) {
                assertEquals(ConnStatus.OK, connection.status());
                PqException failure = assertThrows(PqException.class,
                    () -> PqCluster.drop(peer.host(), "5432"));
                assertEquals(8, failure.kind(), failure::getMessage);
                assertTrue(failure.getMessage().startsWith("dropping the cluster failed: "),
                    failure::getMessage);
            }
        } finally {
            PqCluster.drop(peer.host(), "5432");
        }
        PqCluster.drop(peer.host(), "5432");
    }

    private static TestDatabase peerOf(TestDatabase db) {
        return new TestDatabase(db.mode(), db.host() + "x", db.port(), db.name(),
            db.user(), db.password());
    }

    private static String diagnostics(PqResult result) {
        return ExecStatus.name(result.status()) + ", tag=" + result.commandStatus()
            + ", SQLSTATE=" + result.sqlState() + ", message=" + result.errorMessage();
    }
}
