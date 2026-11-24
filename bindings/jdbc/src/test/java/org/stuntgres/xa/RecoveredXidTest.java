package org.stuntgres.xa;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.Random;
import javax.transaction.xa.XAException;
import javax.transaction.xa.Xid;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

/** Connection-free contracts for recovered XA identifiers and exceptions. */
@UnitTest
class RecoveredXidTest {
    @Test
    void encode() {
        byte[] global = {1, 2, 3};
        byte[] branch = {4};
        Xid xid = new RecoveredXid(1, global, branch);
        assertEquals(1, xid.getFormatId());
        assertArrayEquals(global, xid.getGlobalTransactionId());
        assertArrayEquals(branch, xid.getBranchQualifier());

        // pgjdbc 42.7.13 RecoveredXid.xidToString and toString, including a foreign Xid.
        assertCanonical("1_AQID_BA==", xid);
        assertEquals("1_AQID_BA==", RecoveredXid.xidToString(new ForeignXid(1, global, branch)));
        assertCanonical("9_+/8=_/w==", new RecoveredXid(9,
                new byte[] {(byte) 0xfb, (byte) 0xff}, new byte[] {(byte) 0xff}));
    }

    @Test
    void roundTrip() {
        // pgjdbc 42.7.13 RecoveredXid.xidToString/stringToXid: full bytes and fresh arrays.
        Random random = new Random(851372L);
        int[] sizes = {0, 1, 64};
        for (int globalSize : sizes) {
            for (int branchSize : sizes) {
                byte[] global = randomBytes(random, globalSize);
                byte[] branch = randomBytes(random, branchSize);
                String text = RecoveredXid.xidToString(new RecoveredXid(1, global, branch));
                Xid first = assertDecoded(text, 1, global, branch);
                Xid second = assertDecoded(text, 1, global, branch);
                assertNotSame(first.getGlobalTransactionId(), second.getGlobalTransactionId());
                assertNotSame(first.getBranchQualifier(), second.getBranchQualifier());
            }
        }

        Xid empty = assertDecoded("1__", 1, new byte[0], new byte[0]);
        assertCanonical("1__", empty);
        // pgjdbc 42.7.13 RecoveredXid.hashCode on the decoded empty identifier.
        assertEquals(30784, empty.hashCode());
    }

    @Test
    void negativeFormat() {
        // pgjdbc 42.7.13 RecoveredXid.xidToString/stringToXid preserve signed int bounds.
        assertFormatRoundTrip(-7, new byte[] {1, 2, 3}, new byte[] {4}, "-7_AQID_BA==");
        byte[] empty = new byte[0];
        assertFormatRoundTrip(0, empty, empty, "0__");
        assertFormatRoundTrip(Integer.MIN_VALUE, empty, empty, "-2147483648__");
        assertFormatRoundTrip(Integer.MAX_VALUE, empty, empty, "2147483647__");
    }

    @Test
    void notAnXid() {
        // pgjdbc 42.7.13 RecoveredXid.stringToXid returns null for malformed nonnull text.
        String[] malformed = {
            "abc", "1_x", "", "1_", "_", "__", "x_AQID_BA==", " 1__", "1 __",
            "2147483648__", "-2147483649__", "1_A_BA==", "1_AQ=_BA==", "1_AQ==_B==="
        };
        for (String text : malformed) {
            assertNull(RecoveredXid.stringToXid(text), "text: \"" + text + "\"");
        }
        assertThrows(NullPointerException.class, () -> RecoveredXid.stringToXid(null));

        // pgjdbc 42.7.13 RecoveredXid.stringToXid accepts MIME noise and omitted padding;
        // xidToString and toString normalize the accepted text.
        byte[] global = {1, 2, 3};
        byte[] branch = {4};
        assertCanonical("1_AQID_BA==", assertDecoded("1_AQ_ID_BA==", 1, global, branch));
        assertCanonical("1_AQID_BA==", assertDecoded("+001_A Q\nI!D_B A==", 1, global, branch));
        Xid unpadded = assertDecoded("1_AQ_BA", 1, new byte[] {1}, branch);
        assertCanonical("1_AQ==_BA==", unpadded);
        // pgjdbc 42.7.13 RecoveredXid.hashCode on the decoded unpadded identifier.
        assertEquals(63489, unpadded.hashCode());
        assertCanonical("1__", assertDecoded("1_!!!!_!!!", 1, new byte[0], new byte[0]));
    }

    @Test
    void equality() {
        // pgjdbc 42.7.13 RecoveredXid.equals/hashCode use the three Xid values.
        byte[] global = {1, 2, 3};
        byte[] branch = {4};
        Xid xid = new RecoveredXid(1, global, branch);
        Xid peer = new RecoveredXid(1, global.clone(), branch.clone());
        Xid foreign = new ForeignXid(1, global.clone(), branch.clone());
        assertTrue(xid.equals(xid));
        assertEquals(xid, peer);
        assertEquals(peer, xid);
        assertTrue(xid.equals(foreign));
        // The foreign implementation has identity equality, not RecoveredXid semantics.
        assertFalse(foreign.equals(xid));
        assertEquals(94274, xid.hashCode());
        assertEquals(94274, peer.hashCode());

        assertFalse(xid.equals(null));
        assertFalse(xid.equals(""));
        assertFalse(xid.equals(new RecoveredXid(2, global, branch)));
        assertFalse(xid.equals(new RecoveredXid(1, new byte[] {1, 2, 4}, branch)));
        assertFalse(xid.equals(new RecoveredXid(1, new byte[] {1, 2}, branch)));
        assertFalse(xid.equals(new RecoveredXid(1, global, new byte[] {5})));
        assertFalse(xid.equals(new RecoveredXid(1, global, new byte[] {4, 5})));
    }

    @Test
    void arrayAliasing() {
        // pgjdbc 42.7.13 RecoveredXid constructor/getters retain both array references;
        // equals, hashCode, xidToString and toString reflect later changes.
        byte[] global = {1, 2, 3};
        byte[] branch = {4};
        Xid xid = new RecoveredXid(1, global, branch);
        Xid original = new RecoveredXid(1, global.clone(), branch.clone());
        assertSame(global, xid.getGlobalTransactionId());
        assertSame(branch, xid.getBranchQualifier());
        assertEquals(original, xid);
        assertCanonical("1_AQID_BA==", xid);
        assertEquals(94274, xid.hashCode());

        global[0] = 5;
        assertArrayEquals(new byte[] {5, 2, 3}, xid.getGlobalTransactionId());
        assertFalse(xid.equals(original));
        assertCanonical("1_BQID_BA==", xid);
        assertEquals(98118, xid.hashCode());

        Xid afterGlobal = new RecoveredXid(1, new byte[] {5, 2, 3}, new byte[] {4});
        assertEquals(afterGlobal, xid);
        xid.getBranchQualifier()[0] = 6;
        assertArrayEquals(new byte[] {6}, branch);
        assertFalse(xid.equals(afterGlobal));
        assertCanonical("1_BQID_Bg==", xid);
        assertEquals(100040, xid.hashCode());

        Xid nullable = new RecoveredXid(1, null, null);
        assertNull(nullable.getGlobalTransactionId());
        assertNull(nullable.getBranchQualifier());
        assertEquals(new RecoveredXid(1, null, null), nullable);
        assertEquals(29822, nullable.hashCode());
        assertThrows(NullPointerException.class, nullable::toString);
    }

    @Test
    void noSizeValidation() {
        // pgjdbc 42.7.13 RecoveredXid.xidToString/stringToXid have no XA/SQL size limit.
        Random random = new Random(851372L);
        assertCodecRoundTrip(randomBytes(random, 65), randomBytes(random, 1));
        assertCodecRoundTrip(randomBytes(random, 1), randomBytes(random, 65));
        assertEquals(347, assertCodecRoundTrip(randomBytes(random, 128), randomBytes(random, 128)));
    }

    @Test
    void exception() {
        // pgjdbc 42.7.13 PGXAException constructors, getMessage/getCause/errorCode and
        // inherited initCause: the presence of a cause argument consumes the slot, even null.
        Throwable cause = new IllegalArgumentException("cause");
        assertCauseCanBeSet(new PGXAException("xa message", XAException.XAER_RMERR),
                "xa message", -3, cause);
        assertCauseCanBeSet(new PGXAException((String) null, 9123), null, 9123, cause);
        assertCauseAlreadySet(new PGXAException("xa rollback", cause, XAException.XA_RBROLLBACK),
                "xa rollback", cause, 100);
        assertCauseAlreadySet(new PGXAException(null, cause, 9123), null, cause, 9123);
        assertCauseAlreadySet(new PGXAException("xa message", null, -9182),
                "xa message", null, -9182);
        assertCauseAlreadySet(new PGXAException(cause, Integer.MIN_VALUE),
                null, cause, Integer.MIN_VALUE);
        assertCauseAlreadySet(new PGXAException((Throwable) null, Integer.MAX_VALUE),
                null, null, Integer.MAX_VALUE);
    }

    private static byte[] randomBytes(Random random, int size) {
        byte[] bytes = new byte[size];
        random.nextBytes(bytes);
        return bytes;
    }

    private static void assertCanonical(String text, Xid xid) {
        assertEquals(text, RecoveredXid.xidToString(xid));
        assertEquals(text, xid.toString());
    }

    private static Xid assertDecoded(String text, int format, byte[] global, byte[] branch) {
        Xid xid = RecoveredXid.stringToXid(text);
        assertNotNull(xid, text);
        assertEquals(format, xid.getFormatId(), text);
        assertArrayEquals(global, xid.getGlobalTransactionId(), text);
        assertArrayEquals(branch, xid.getBranchQualifier(), text);
        return xid;
    }

    private static void assertFormatRoundTrip(int format, byte[] global, byte[] branch, String text) {
        assertCanonical(text, new RecoveredXid(format, global, branch));
        assertDecoded(text, format, global, branch);
    }

    private static int assertCodecRoundTrip(byte[] global, byte[] branch) {
        String text = RecoveredXid.xidToString(new RecoveredXid(1, global, branch));
        assertDecoded(text, 1, global, branch);
        return text.length();
    }

    private static void assertCauseCanBeSet(XAException exception, String message, int code,
            Throwable cause) {
        assertException(exception, message, null, code);
        assertSame(exception, exception.initCause(cause));
        assertSame(cause, exception.getCause());
        assertThrows(IllegalStateException.class, () -> exception.initCause(null));
    }

    private static void assertCauseAlreadySet(XAException exception, String message,
            Throwable cause, int code) {
        assertException(exception, message, cause, code);
        assertThrows(IllegalStateException.class, () -> exception.initCause(null));
        assertSame(cause, exception.getCause());
    }

    private static void assertException(XAException exception, String message, Throwable cause,
            int code) {
        assertEquals(message, exception.getMessage());
        assertSame(cause, exception.getCause());
        assertEquals(code, exception.errorCode);
    }

    private static final class ForeignXid implements Xid {
        private final int format;
        private final byte[] global;
        private final byte[] branch;

        private ForeignXid(int format, byte[] global, byte[] branch) {
            this.format = format;
            this.global = global;
            this.branch = branch;
        }

        /** Returns the supplied format. */
        @Override
        public int getFormatId() {
            return format;
        }

        /** Returns the supplied global identifier. */
        @Override
        public byte[] getGlobalTransactionId() {
            return global;
        }

        /** Returns the supplied branch qualifier. */
        @Override
        public byte[] getBranchQualifier() {
            return branch;
        }
    }
}
