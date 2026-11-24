package org.stuntgres.xa;

import java.util.Arrays;
import java.util.Base64;
import java.util.Objects;
import javax.transaction.xa.Xid;

/** An XA identifier represented by a format and two retained byte arrays. */
final class RecoveredXid implements Xid {
    private final int formatId;
    private final byte[] globalTransactionId;
    private final byte[] branchQualifier;

    RecoveredXid(int formatId, byte[] globalTransactionId, byte[] branchQualifier) {
        this.formatId = formatId;
        this.globalTransactionId = globalTransactionId;
        this.branchQualifier = branchQualifier;
    }

    /** Returns the format identifier. */
    @Override
    public int getFormatId() {
        return formatId;
    }

    /** Returns the retained global transaction identifier array, without copying. */
    @Override
    public byte[] getGlobalTransactionId() {
        return globalTransactionId;
    }

    /** Returns the retained branch qualifier array, without copying. */
    @Override
    public byte[] getBranchQualifier() {
        return branchQualifier;
    }

    /** Compares the format and current byte contents with those of another Xid. */
    @Override
    public boolean equals(Object other) {
        return this == other || (other instanceof Xid xid
                && formatId == xid.getFormatId()
                && Arrays.equals(globalTransactionId, xid.getGlobalTransactionId())
                && Arrays.equals(branchQualifier, xid.getBranchQualifier()));
    }

    /** Hashes the format and current byte contents. */
    @Override
    public int hashCode() {
        int branchHash = 31 + Arrays.hashCode(branchQualifier);
        return 31 * (31 * branchHash + formatId) + Arrays.hashCode(globalTransactionId);
    }

    /** Returns the encoded identifier used for PostgreSQL prepared transactions. */
    @Override
    public String toString() {
        return xidToString(this);
    }

    static String xidToString(Xid xid) {
        byte[] global = xid.getGlobalTransactionId();
        byte[] branch = xid.getBranchQualifier();
        // Missing byte arrays fail before consulting a foreign Xid's format getter.
        Objects.requireNonNull(global);
        Objects.requireNonNull(branch);
        Base64.Encoder encoder = Base64.getEncoder();
        return xid.getFormatId() + "_" + encoder.encodeToString(global)
                + "_" + encoder.encodeToString(branch);
    }

    /** Returns null for malformed text; a null input is not an encoded identifier. */
    static Xid stringToXid(String text) {
        int firstSeparator = text.indexOf('_');
        int lastSeparator = text.lastIndexOf('_');
        if (firstSeparator == lastSeparator) {
            return null;
        }

        try {
            int format = Integer.parseInt(text, 0, firstSeparator, 10);
            Base64.Decoder decoder = Base64.getMimeDecoder();
            byte[] global = decoder.decode(text.substring(firstSeparator + 1, lastSeparator));
            byte[] branch = decoder.decode(text.substring(lastSeparator + 1));
            return new RecoveredXid(format, global, branch);
        } catch (IllegalArgumentException malformed) {
            return null;
        }
    }
}
