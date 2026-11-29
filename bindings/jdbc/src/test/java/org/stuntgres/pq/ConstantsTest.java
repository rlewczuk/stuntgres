package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ConstantsTest {
    @Test
    void connStatus() {
        assertEquals(0, ConnStatus.OK);
        assertEquals(1, ConnStatus.BAD);
        assertEquals("CONNECTION_OK", ConnStatus.name(0));
        assertEquals("CONNECTION_BAD", ConnStatus.name(1));
        assertEquals("CONNECTION_7", ConnStatus.name(7));
    }

    @Test
    void execStatus() {
        assertEquals(0, ExecStatus.EMPTY_QUERY);
        assertEquals(1, ExecStatus.COMMAND_OK);
        assertEquals(2, ExecStatus.TUPLES_OK);
        assertEquals(3, ExecStatus.COPY_OUT);
        assertEquals(4, ExecStatus.COPY_IN);
        assertEquals(5, ExecStatus.BAD_RESPONSE);
        assertEquals(6, ExecStatus.NONFATAL_ERROR);
        assertEquals(7, ExecStatus.FATAL_ERROR);
        assertEquals(8, ExecStatus.COPY_BOTH);
        assertEquals(9, ExecStatus.SINGLE_TUPLE);
        assertEquals(10, ExecStatus.PIPELINE_SYNC);
        assertEquals(11, ExecStatus.PIPELINE_ABORTED);
        assertEquals(12, ExecStatus.TUPLES_CHUNK);
        assertEquals("PGRES_TUPLES_OK", ExecStatus.name(2));
        assertEquals("PGRES_FATAL_ERROR", ExecStatus.name(7));
        assertEquals("PGRES_TUPLES_CHUNK", ExecStatus.name(12));
        assertEquals("PGRES_13", ExecStatus.name(13));
        assertEquals("PGRES_-1", ExecStatus.name(-1));
    }

    @Test
    void transactionStatus() {
        assertEquals(0, TransactionStatus.IDLE);
        assertEquals(1, TransactionStatus.ACTIVE);
        assertEquals(2, TransactionStatus.INTRANS);
        assertEquals(3, TransactionStatus.INERROR);
        assertEquals(4, TransactionStatus.UNKNOWN);
        assertEquals("PQTRANS_IDLE", TransactionStatus.name(0));
        assertEquals("PQTRANS_INERROR", TransactionStatus.name(3));
        assertEquals("PQTRANS_9", TransactionStatus.name(9));
    }

    @Test
    void diagField() {
        String fields = new String(new char[] {
            (char) DiagField.SEVERITY,
            (char) DiagField.SEVERITY_NONLOCALIZED,
            (char) DiagField.SQLSTATE,
            (char) DiagField.MESSAGE_PRIMARY,
            (char) DiagField.MESSAGE_DETAIL,
            (char) DiagField.MESSAGE_HINT,
            (char) DiagField.STATEMENT_POSITION,
            (char) DiagField.INTERNAL_POSITION,
            (char) DiagField.INTERNAL_QUERY,
            (char) DiagField.CONTEXT,
            (char) DiagField.SCHEMA_NAME,
            (char) DiagField.TABLE_NAME,
            (char) DiagField.COLUMN_NAME,
            (char) DiagField.DATATYPE_NAME,
            (char) DiagField.CONSTRAINT_NAME,
            (char) DiagField.SOURCE_FILE,
            (char) DiagField.SOURCE_LINE,
            (char) DiagField.SOURCE_FUNCTION,
        });
        assertEquals("SVCMDHPpqWstcdnFLR", fields);
    }

    @Test
    void feature() {
        assertEquals(0, Feature.CLOSE_PREPARED);
        assertEquals(1, Feature.CLOSE_PORTAL);
        assertEquals(2, Feature.SOCKET_POLL);
        assertEquals(3, Feature.CURRENT_TIME_USEC);
        assertEquals(4, Feature.CHUNKED_ROWS);
        assertEquals(5, Feature.EXT_VERSION);
        assertEquals(6, Feature.EXT_CLUSTER_DROP);
        assertEquals(7, Feature.EXT_RESET);
        assertEquals(8, Feature.EXT_DUMP);
        assertEquals(9, Feature.EXT_RESTORE);
        assertEquals(10, Feature.EXT_BIND_PORTAL);
        assertEquals(11, Feature.EXT_EXECUTE_PORTAL);
        assertEquals(12, Feature.EXT_RESULT_SUSPENDED);
        assertEquals(13, Feature.COUNT);
        assertEquals("closePrepared", Feature.name(0));
        assertEquals("setChunkedRowsMode", Feature.name(4));
        assertEquals("Xversion", Feature.name(5));
        assertEquals("Xrestore", Feature.name(9));
        assertEquals("XbindPortal", Feature.name(10));
        assertEquals("XexecutePortal", Feature.name(11));
        assertEquals("XresultSuspended", Feature.name(12));
    }

    @Test
    void headersAreGenerated() throws IOException {
        Path buildDirectory = Path.of(System.getProperty("stuntgres.test.builddir"));
        Path execStatusHeader = buildDirectory.resolve("jni/org_stuntgres_pq_ExecStatus.h");
        Path featureHeader = buildDirectory.resolve("jni/org_stuntgres_pq_Feature.h");
        assertTrue(Files.isRegularFile(execStatusHeader));
        assertTrue(Files.isRegularFile(featureHeader));
        assertTrue(Files.readAllLines(execStatusHeader)
            .contains("#define org_stuntgres_pq_ExecStatus_TUPLES_OK 2L"));
    }
}
