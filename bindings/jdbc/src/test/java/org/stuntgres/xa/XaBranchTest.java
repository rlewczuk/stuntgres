package org.stuntgres.xa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;
import static org.stuntgres.testing.JdbcAsserts.queryString;

import java.sql.Connection;
import java.sql.SQLException;
import javax.transaction.xa.XAException;
import javax.transaction.xa.XAResource;
import javax.transaction.xa.Xid;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;

/**
 * The XA branch state machine of part XA-02A (JDBC-FEATURES 10.3): start, end, forget,
 * isSameRM, the timeouts and the restricted handle. Expected codes, states and object
 * identities were recorded once with pgjdbc 42.7.13 against PostgreSQL 18.6 in
 * {@code probe/pgjdbc-probe.txt}; the line numbers below name that recording. Where
 * design 10.3 switches autocommit off on a start, the test asserts the design and the
 * probe's {@code true} is recorded in the decisions of the part.
 */
@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class XaBranchTest {
    @Test
    void startEnd(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            assertEquals(XaBranch.IDLE, branch.state);
            assertSame(physical, branch.connection);
            Xid a = xid(1);
            Connection handle = branch.getConnection();
            // probe/pgjdbc-probe.txt:8-9: a distinct handle with autocommit on.
            assertNotSame(physical, handle);
            assertTrue(handle.getAutoCommit());
            branch.start(a, XAResource.TMNOFLAGS);
            // probe/pgjdbc-probe.txt:13-15
            assertEquals(XaBranch.ACTIVE, branch.state);
            assertEquals(a, branch.currentXid);
            assertNull(branch.preparedXid);
            // design 10.3 line 1070: start switches autocommit off (probe:16 says true).
            assertFalse(physical.getAutoCommit());
            // probe/pgjdbc-probe.txt:18: statements still run inside the branch.
            assertEquals("1", queryString(handle, "SELECT 1"));
            branch.end(a, XAResource.TMSUCCESS);
            // probe/pgjdbc-probe.txt:20-21
            assertEquals(XaBranch.ENDED, branch.state);
            assertEquals(a, branch.currentXid);
            // probe/pgjdbc-probe.txt:22 says true; design 10.3 keeps autocommit off.
            assertFalse(physical.getAutoCommit());
        } finally {
            branch.close();
        }
    }

    @Test
    void badFlags(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            Xid a = xid(1);
            // probe/pgjdbc-probe.txt:33-34: unknown start flags are invalid.
            assertXaError(XAException.XAER_INVAL,
                    () -> branch.start(a, XAResource.TMSUSPEND));
            assertXaError(XAException.XAER_INVAL, () -> branch.start(a, 0x1234));
            // probe/pgjdbc-probe.txt:37-38: resume and join are not available in IDLE.
            assertXaError(XAException.XAER_RMERR, () -> branch.start(a, XAResource.TMRESUME));
            assertXaError(XAException.XAER_RMERR, () -> branch.start(a, XAResource.TMJOIN));
            // A refused start changes nothing.
            assertEquals(XaBranch.IDLE, branch.state);
            assertNull(branch.currentXid);
            assertTrue(physical.getAutoCommit());
            branch.start(a, XAResource.TMNOFLAGS);
            // probe/pgjdbc-probe.txt:53-55
            assertXaError(XAException.XAER_RMERR, () -> branch.end(a, XAResource.TMSUSPEND));
            assertXaError(XAException.XAER_INVAL, () -> branch.end(a, 0x1234));
            assertEquals(XaBranch.ACTIVE, branch.state);
            assertEquals(a, branch.currentXid);
        } finally {
            branch.close();
        }
    }

    @Test
    void nullXid(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            Xid a = xid(1);
            // probe/pgjdbc-probe.txt:35-36, 50
            assertXaError(XAException.XAER_INVAL,
                    () -> branch.start(null, XAResource.TMNOFLAGS));
            assertXaError(XAException.XAER_INVAL,
                    () -> branch.start(null, XAResource.TMRESUME));
            assertXaError(XAException.XAER_INVAL,
                    () -> branch.end(null, XAResource.TMSUCCESS));
            assertEquals(XaBranch.IDLE, branch.state);
            assertNull(branch.currentXid);
            assertTrue(physical.getAutoCommit());
            branch.start(a, XAResource.TMNOFLAGS);
            // probe/pgjdbc-probe.txt:52
            assertXaError(XAException.XAER_INVAL,
                    () -> branch.end(null, XAResource.TMSUCCESS));
            assertEquals(XaBranch.ACTIVE, branch.state);
            assertEquals(a, branch.currentXid);
        } finally {
            branch.close();
        }
    }

    @Test
    void startWhileActive(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            Xid a = xid(1);
            branch.start(a, XAResource.TMNOFLAGS);
            // probe/pgjdbc-probe.txt:41-43
            assertXaError(XAException.XAER_PROTO, () -> branch.start(a, XAResource.TMNOFLAGS));
            assertXaError(XAException.XAER_PROTO, () -> branch.start(a, XAResource.TMJOIN));
            assertEquals(XaBranch.ACTIVE, branch.state);
            assertEquals(a, branch.currentXid);
        } finally {
            branch.close();
        }
    }

    @Test
    void endWithoutStart(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            Xid a = xid(1);
            Xid b = xid(2);
            // probe/pgjdbc-probe.txt:49
            assertXaError(XAException.XAER_PROTO, () -> branch.end(a, XAResource.TMSUCCESS));
            assertEquals(XaBranch.IDLE, branch.state);
            branch.start(a, XAResource.TMNOFLAGS);
            // probe/pgjdbc-probe.txt:51, 55
            assertXaError(XAException.XAER_PROTO, () -> branch.end(b, XAResource.TMSUCCESS));
            assertEquals(XaBranch.ACTIVE, branch.state);
            assertEquals(a, branch.currentXid);
            branch.end(a, XAResource.TMSUCCESS);
            // probe/pgjdbc-probe.txt:56-57
            assertEquals(XaBranch.ENDED, branch.state);
            // probe/pgjdbc-probe.txt:58: a second end of the same branch is refused.
            assertXaError(XAException.XAER_PROTO, () -> branch.end(a, XAResource.TMSUCCESS));
            assertEquals(XaBranch.ENDED, branch.state);
        } finally {
            branch.close();
        }
    }

    @Test
    void joinAfterEnd(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            Xid a = xid(1);
            Xid b = xid(2);
            branch.start(a, XAResource.TMNOFLAGS);
            branch.end(a, XAResource.TMSUCCESS);
            assertEquals(XaBranch.ENDED, branch.state);
            // probe/pgjdbc-probe.txt:44-45: the same xid may join the ended branch.
            branch.start(a, XAResource.TMJOIN);
            assertEquals(XaBranch.ACTIVE, branch.state);
            assertEquals(a, branch.currentXid);
            assertFalse(physical.getAutoCommit());
            // probe/pgjdbc-probe.txt:26-27
            branch.end(a, XAResource.TMFAIL);
            assertEquals(XaBranch.ENDED, branch.state);
            // probe/pgjdbc-probe.txt:46-48: no other xid, and no new branch, after end.
            assertXaError(XAException.XAER_RMERR, () -> branch.start(b, XAResource.TMJOIN));
            assertEquals(XaBranch.ENDED, branch.state);
            assertXaError(XAException.XAER_RMERR, () -> branch.start(a, XAResource.TMNOFLAGS));
            assertEquals(XaBranch.ENDED, branch.state);
        } finally {
            branch.close();
        }
    }

    @Test
    void forget(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            Xid a = xid(1);
            // probe/pgjdbc-probe.txt:59
            assertXaError(XAException.XAER_NOTA, () -> branch.forget(a));
            assertEquals(XaBranch.IDLE, branch.state);
            branch.start(a, XAResource.TMNOFLAGS);
            // probe/pgjdbc-probe.txt:60-62
            assertXaError(XAException.XAER_NOTA, () -> branch.forget(a));
            assertXaError(XAException.XAER_NOTA, () -> branch.forget(null));
            assertEquals(XaBranch.ACTIVE, branch.state);
            assertEquals(a, branch.currentXid);
        } finally {
            branch.close();
        }
    }

    @Test
    void isSameRM(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        TestBranch other = null;
        try {
            // probe/pgjdbc-probe.txt:1-4
            assertSame(branch, branch.getXAResource());
            assertTrue(branch.isSameRM(branch));
            other = new TestBranch((BaseConnection) db.connect());
            assertFalse(branch.isSameRM(other));
            assertFalse(branch.isSameRM(null));
        } finally {
            if (other != null) {
                other.close();
            }
            branch.close();
        }
    }

    @Test
    void timeouts(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            // probe/pgjdbc-probe.txt:5-7
            assertEquals(0, branch.getTransactionTimeout());
            assertFalse(branch.setTransactionTimeout(5));
            assertEquals(0, branch.getTransactionTimeout());
        } finally {
            branch.close();
        }
    }

    @Test
    void restrictedHandle(TestDatabase db) throws Exception {
        BaseConnection physical = (BaseConnection) db.connect();
        TestBranch branch = new TestBranch(physical);
        try {
            Xid a = xid(1);
            physical.setAutoCommit(false);
            Connection handle = branch.getConnection();
            // probe/pgjdbc-probe.txt:8-11, 63: getConnection restores autocommit in IDLE.
            assertNotSame(physical, handle);
            assertTrue(physical.getAutoCommit());
            assertTrue(handle.getAutoCommit());
            assertEquals(XaBranch.IDLE, branch.state);
            // A handle outside a branch reports the physical autocommit error (CORE 6.2).
            assertSqlState("25P01", () -> handle.commit());
            branch.start(a, XAResource.TMNOFLAGS);
            // probe/pgjdbc-probe.txt:65-69: an active branch refuses transaction control.
            assertSqlState("55000", () -> handle.commit());
            assertSqlState("55000", () -> handle.rollback());
            assertSqlState("55000", () -> handle.setAutoCommit(true));
            assertSqlState("55000", () -> handle.setAutoCommit(false));
            assertSqlState("55000", () -> handle.setSavepoint());
            // probe/pgjdbc-probe.txt:70-72: statements still work.
            assertEquals("1", queryString(handle, "SELECT 1"));
            assertEquals(XaBranch.ACTIVE, branch.state);
            branch.end(a, XAResource.TMSUCCESS);
            // probe/pgjdbc-probe.txt:73-76: ENDED still refuses transaction control.
            assertSqlState("55000", () -> handle.commit());
            assertSqlState("55000", () -> handle.rollback());
            assertSqlState("55000", () -> handle.setAutoCommit(true));
            assertEquals(XaBranch.ENDED, branch.state);
        } finally {
            branch.close();
        }
    }

    /** A concrete branch whose four XA-02B operations are outside this part. */
    private static final class TestBranch extends XaBranch {
        TestBranch(BaseConnection connection) throws SQLException {
            super(connection);
        }

        @Override
        public int prepare(Xid xid) {
            throw new UnsupportedOperationException();
        }

        @Override
        public void commit(Xid xid, boolean onePhase) {
            throw new UnsupportedOperationException();
        }

        @Override
        public void rollback(Xid xid) {
            throw new UnsupportedOperationException();
        }

        @Override
        public Xid[] recover(int flag) {
            throw new UnsupportedOperationException();
        }
    }

    private static Xid xid(int branch) {
        return new RecoveredXid(1, new byte[] {0x67, 0x74, 0x72, 0x69, 0x64},
                new byte[] {(byte) branch});
    }

    private static void assertXaError(int expectedCode, Executable action) {
        PGXAException failure = assertThrows(PGXAException.class, action);
        assertEquals(expectedCode, failure.errorCode);
    }
}