package org.stuntgres.xa;

import static org.junit.jupiter.api.Assertions.*;
import static org.stuntgres.testing.JdbcAsserts.queryString;
import static org.stuntgres.testing.JdbcAsserts.rows;
import static org.stuntgres.testing.JdbcAsserts.update;

import java.sql.Connection;
import java.sql.SQLException;
import java.util.List;
import javax.transaction.xa.XAException;
import javax.transaction.xa.XAResource;
import javax.transaction.xa.Xid;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.PGConnection;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.pq.TransactionStatus;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

/**
 * XA prepare, commit, rollback and recover of part XA-02B (JDBC-FEATURES 10.2-10.3).
 * Expected codes, states, field values and counts were recorded with pgjdbc 42.7.13
 * against PostgreSQL 18.6 in {@code probe/pgjdbc-probe.txt}; the probe line numbers below
 * name that recording. Where design 10.3 differs from the recording the design wins and
 * the probe value is listed in the decisions of the part.
 */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class XaCompleteTest {
    private static final String PREPARED = "SELECT count(*) FROM pg_catalog.pg_prepared_xacts"
            + " WHERE database = pg_catalog.current_database()";

    @Test
    void twoPhaseCommit(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            assertTrue(branch.connection.getAutoCommit());
            Xid a = xid(1);
            branch.start(a, XAResource.TMNOFLAGS);
            assertBranch(branch, XaBranch.ACTIVE, a, null, null); // probe:1-3
            assertFalse(branch.connection.getAutoCommit());
            update(branch.connection, "INSERT INTO xa_complete VALUES (1)");
            branch.end(a, XAResource.TMSUCCESS);
            assertEquals(XaBranch.ENDED, branch.state);
            assertEquals(XAResource.XA_OK, branch.prepare(a));
            assertBranch(branch, XaBranch.IDLE, null, a, null); // probe:4-10
            assertTrue(branch.connection.getAutoCommit());
            assertEquals(TransactionStatus.IDLE, branch.connection.transactionStatus());
            assertEquals("1", prepared(db));
            branch.commit(a, false);
            assertBranch(branch, XaBranch.IDLE, null, a, a); // probe:11-14
            assertTrue(branch.connection.getAutoCommit());
            assertEquals("1", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("0", prepared(db));
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void twoPhaseRollback(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = ended(branch, 2, "INSERT INTO xa_complete VALUES (1)");
            assertEquals(XAResource.XA_OK, branch.prepare(a));
            assertEquals("1", prepared(db));
            branch.rollback(a);
            assertBranch(branch, XaBranch.IDLE, null, a, null); // probe:15-20
            assertTrue(branch.connection.getAutoCommit());
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("0", prepared(db));
            PGXAException missing = assertThrows(PGXAException.class, () -> branch.rollback(a));
            assertEquals(XAException.XAER_NOTA, missing.errorCode);
            assertEquals("42704", ((SQLException) missing.getCause()).getSQLState());
            assertEquals(XaBranch.IDLE, branch.state);
            assertEquals("0", prepared(db)); // probe:88
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void onePhase(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = ended(branch, 3, "INSERT INTO xa_complete VALUES (1)");
            branch.commit(a, true);
            assertBranch(branch, XaBranch.IDLE, null, null, a); // probe:21-26
            assertTrue(branch.connection.getAutoCommit());
            assertEquals("1", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("0", prepared(db));
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void rollbackActive(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = ended(branch, 4, "INSERT INTO xa_complete VALUES (1)");
            branch.rollback(a);
            assertBranch(branch, XaBranch.IDLE, null, null, null); // probe:27-32
            assertTrue(branch.connection.getAutoCommit());
            assertEquals(TransactionStatus.IDLE, branch.connection.transactionStatus());
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("0", prepared(db));
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void rollbackOtherBranchWithLocalTransaction(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid prepared = ended(branch, 16, "INSERT INTO xa_complete VALUES (1)");
            assertEquals(XAResource.XA_OK, branch.prepare(prepared));
            assertEquals("1", prepared(db));
            Xid active = ended(branch, 17, "INSERT INTO xa_complete VALUES (2)");
            assertXaError(XAException.XAER_RMFAIL, () -> branch.rollback(prepared));
            assertBranch(branch, XaBranch.ENDED, active, null, null);
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("1", prepared(db));
            branch.rollback(active);
            assertBranch(branch, XaBranch.IDLE, null, null, null);
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("1", prepared(db));
            branch.rollback(prepared);
            assertEquals("0", prepared(db));
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void recover(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        PGXAConnection observer = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = ended(branch, 5, "INSERT INTO xa_complete VALUES (1)");
            assertEquals(XAResource.XA_OK, branch.prepare(a)); // probe:33
            Xid[] started = observer.recover(XAResource.TMSTARTRSCAN);
            assertEquals(1, started.length);
            assertEquals(a, started[0]); // probe:34-35
            assertEquals(0, observer.recover(XAResource.TMNOFLAGS).length);
            assertEquals(0, observer.recover(XAResource.TMENDRSCAN).length);
            Xid[] both = observer.recover(XAResource.TMSTARTRSCAN | XAResource.TMENDRSCAN);
            assertEquals(1, both.length);
            assertEquals(a, both[0]); // probe:36-38
            assertXaError(XAException.XAER_INVAL, () -> observer.recover(0x1234));
            assertEquals(0, observer.recover(0).length); // probe:39-40
            assertEquals("1", prepared(db));
            observer.commit(a, false);
            assertEquals("1", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("0", prepared(db)); // probe:41-42
        } finally {
            cleanup(db, branch, observer);
        }
    }

    @Test
    void recoverAfterReconnect(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        PGXAConnection second = null;
        try {
            Xid a = ended(branch, 6, "INSERT INTO xa_complete VALUES (1)");
            assertEquals(XAResource.XA_OK, branch.prepare(a));
            branch.close();
            assertEquals("1", prepared(db)); // probe:43-44
            second = new PGXAConnection((BaseConnection) db.connect());
            Xid[] recovered = second.recover(XAResource.TMSTARTRSCAN);
            assertEquals(1, recovered.length);
            assertEquals(a, recovered[0]); // probe:45-46
            second.commit(a, false);
            assertTrue(second.connection.getAutoCommit());
            assertEquals("1", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("0", prepared(db)); // probe:47-49
        } finally {
            cleanup(db, branch, second);
        }
    }

    @Test
    void foreignGid(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection observer = null;
        try {
            for (String gid : new String[] {"plain_foreign_gid", "a_b", "1_%%%_%%%"}) {
                try (Connection c = db.connect()) {
                    PGConnection pg = (PGConnection) c;
                    update(c, "BEGIN", "INSERT INTO xa_complete VALUES (1)",
                            "PREPARE TRANSACTION " + pg.escapeLiteral(gid));
                }
            }
            assertEquals("3", prepared(db));
            observer = new PGXAConnection((BaseConnection) db.connect());
            Xid[] recovered = observer.recover(XAResource.TMSTARTRSCAN);
            assertEquals(1, recovered.length); // probe:50-54
            assertEquals(1, recovered[0].getFormatId());
            assertEquals(0, recovered[0].getGlobalTransactionId().length);
            assertEquals(0, recovered[0].getBranchQualifier().length); // probe:55-58
        } finally {
            cleanup(db, observer);
        }
    }

    @Test
    void prepareBeforeEnd(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = xid(7);
            branch.start(a, XAResource.TMNOFLAGS);
            update(branch.connection, "INSERT INTO xa_complete VALUES (1)");
            assertXaError(XAException.XAER_INVAL, () -> branch.prepare(a)); // probe:60-62
            assertBranch(branch, XaBranch.ACTIVE, a, null, null);
            assertEquals("0", prepared(db));
            branch.end(a, XAResource.TMSUCCESS);
            assertEquals(XAResource.XA_OK, branch.prepare(a)); // probe:63
            assertBranch(branch, XaBranch.IDLE, null, a, null);
            assertEquals("1", prepared(db));
            assertXaError(XAException.XAER_PROTO, () -> branch.prepare(a)); // probe:92
            assertBranch(branch, XaBranch.IDLE, null, a, null);
            assertEquals("1", prepared(db));
            branch.rollback(a);
            assertEquals(XaBranch.IDLE, branch.state);
            assertEquals("0", prepared(db));
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_complete"));
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void prepareUnknown(TestDatabase db) throws Exception {
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            assertXaError(XAException.XAER_NOTA, () -> branch.prepare(xid(8))); // probe:64-65
            assertBranch(branch, XaBranch.IDLE, null, null, null);
            assertEquals("0", prepared(db));
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void commitUnknown(TestDatabase db) throws Exception {
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            PGXAException missing = assertThrows(PGXAException.class,
                    () -> branch.commit(xid(9), false));
            assertEquals(XAException.XAER_NOTA, missing.errorCode);
            assertEquals("42704", ((SQLException) missing.getCause()).getSQLState()); // probe:66
            assertBranch(branch, XaBranch.IDLE, null, null, null);
            assertEquals(TransactionStatus.IDLE, branch.connection.transactionStatus());
            assertEquals("0", prepared(db)); // probe:67-68
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void onePhaseAfterPrepare(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = ended(branch, 10, "INSERT INTO xa_complete VALUES (1)");
            assertEquals(XAResource.XA_OK, branch.prepare(a));
            assertEquals("1", prepared(db));
            assertXaError(XAException.XAER_PROTO, () -> branch.commit(a, true)); // probe:69-72
            assertBranch(branch, XaBranch.IDLE, null, a, null);
            assertEquals("1", prepared(db));
            branch.rollback(a);
            assertEquals("0", prepared(db));
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_complete")); // probe:73-74
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void commitBeforeEnd(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = xid(11);
            branch.start(a, XAResource.TMNOFLAGS);
            update(branch.connection, "INSERT INTO xa_complete VALUES (1)");
            assertXaError(XAException.XAER_PROTO, () -> branch.commit(a, true)); // probe:75-77
            assertBranch(branch, XaBranch.ACTIVE, a, null, null);
            branch.rollback(a);
            assertBranch(branch, XaBranch.IDLE, null, null, null);
            assertEquals(TransactionStatus.IDLE, branch.connection.transactionStatus());
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_complete"));
            assertEquals("0", prepared(db)); // probe:78-79
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void integrityAtCommit(TestDatabase db) throws Exception {
        try (Connection c = db.connect()) {
            update(c, "DROP TABLE IF EXISTS xa_integrity",
                    "CREATE TABLE xa_integrity (v integer, CONSTRAINT xa_integrity_u"
                    + " UNIQUE (v) DEFERRABLE INITIALLY DEFERRED)");
        }
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            Xid a = ended(branch, 12, "INSERT INTO xa_integrity VALUES (1)",
                    "INSERT INTO xa_integrity VALUES (1)");
            PGXAException failure = assertThrows(PGXAException.class,
                    () -> branch.commit(a, true));
            assertEquals(XAException.XA_RBINTEGRITY, failure.errorCode); // probe:80
            assertEquals("23505", ((SQLException) failure.getCause()).getSQLState());
            assertBranch(branch, XaBranch.ENDED, a, null, null);
            assertEquals(TransactionStatus.IDLE, branch.connection.transactionStatus());
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_integrity"));
            assertEquals("0", prepared(db)); // probe:81-85
            branch.rollback(a);
            assertBranch(branch, XaBranch.IDLE, null, null, null);
            assertEquals("0", cell(db, "SELECT count(*) FROM xa_integrity")); // probe:86-87
        } finally {
            cleanup(db, branch);
        }
    }

    @Test
    void autocommitRestored(TestDatabase db) throws Exception {
        table(db);
        PGXAConnection branch = new PGXAConnection((BaseConnection) db.connect());
        try {
            assertTrue(branch.connection.getAutoCommit());
            Xid a = xid(13);
            branch.start(a, XAResource.TMNOFLAGS);
            assertFalse(branch.connection.getAutoCommit());
            update(branch.connection, "INSERT INTO xa_complete VALUES (1)");
            branch.end(a, XAResource.TMSUCCESS);
            branch.commit(a, true);
            assertTrue(branch.connection.getAutoCommit());
            branch.connection.setAutoCommit(false);
            Xid b = xid(14);
            branch.start(b, XAResource.TMNOFLAGS);
            assertFalse(branch.connection.getAutoCommit());
            update(branch.connection, "INSERT INTO xa_complete VALUES (2)");
            branch.end(b, XAResource.TMSUCCESS);
            branch.rollback(b);
            assertFalse(branch.connection.getAutoCommit());
            Xid c = xid(15);
            branch.start(c, XAResource.TMNOFLAGS);
            assertFalse(branch.connection.getAutoCommit());
            update(branch.connection, "INSERT INTO xa_complete VALUES (3)");
            branch.end(c, XAResource.TMSUCCESS);
            assertEquals(XAResource.XA_OK, branch.prepare(c));
            assertFalse(branch.connection.getAutoCommit());
            branch.commit(c, false);
            assertFalse(branch.connection.getAutoCommit());
            assertEquals("2", cell(db, "SELECT count(*) FROM xa_complete")); // probe:24, 29
        } finally {
            cleanup(db, branch);
        }
    }

    private static Xid xid(int branch) {
        return new RecoveredXid(1, new byte[] {0x67, 0x74, 0x72, 0x69, 0x64},
                new byte[] {(byte) branch});
    }
    private static void assertBranch(PGXAConnection branch, int state, Xid current,
            Xid prepared, Xid committed) {
        assertEquals(state, branch.state);
        assertEquals(current, branch.currentXid);
        assertEquals(prepared, branch.preparedXid);
        assertEquals(committed, branch.committedXid);
    }
    private static Xid ended(PGXAConnection branch, int number, String... statements)
            throws Exception {
        Xid xid = xid(number);
        branch.start(xid, XAResource.TMNOFLAGS);
        update(branch.connection, statements);
        branch.end(xid, XAResource.TMSUCCESS);
        return xid;
    }
    private static String cell(TestDatabase db, String sql) throws SQLException {
        try (Connection c = db.connect()) {
            return queryString(c, sql);
        }
    }
    private static String prepared(TestDatabase db) throws SQLException {
        return cell(db, PREPARED);
    }
    private static void table(TestDatabase db) throws SQLException {
        try (Connection c = db.connect()) {
            update(c, "DROP TABLE IF EXISTS xa_complete", "CREATE TABLE xa_complete (id integer)");
        }
    }
    private static void cleanup(TestDatabase db, PGXAConnection... branches) throws SQLException {
        for (PGXAConnection branch : branches) {
            if (branch != null) {
                branch.close();
            }
        }
        try (Connection c = db.connect()) {
            for (List<String> row : rows(c, "SELECT gid FROM pg_catalog.pg_prepared_xacts"
                    + " WHERE database = pg_catalog.current_database()")) {
                update(c, "ROLLBACK PREPARED " + ((PGConnection) c).escapeLiteral(row.get(0)));
            }
        }
    }
    private static void assertXaError(int expected, Executable action) {
        assertEquals(expected, assertThrows(PGXAException.class, action).errorCode);
    }
}