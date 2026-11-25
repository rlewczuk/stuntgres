package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.Objects;

/** The COPY sub-protocol. */
public abstract class ConnCopy extends ConnNotify {
    ConnCopy(long handle) {
        super(handle);
    }

    /**
     * Sends data of a COPY FROM STDIN in progress.
     *
     * @param buffer the data
     * @param offset first byte
     * @param length number of bytes
     * @throws PqException kind CALL_FAILED when the library reports failure
     */
    public final void putCopyData(byte[] buffer, int offset, int length) throws PqException {
        try {
            Objects.checkFromIndexSize(offset, length, buffer.length);
            long h = handle();
            if (length > 0
                    && PqLibrary.checkedCode(putCopyData0(h, buffer, offset, length)) != 1) {
                throw new PqException(PqException.CALL_FAILED,
                    "sending COPY data failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Ends a COPY FROM STDIN; afterwards collect the result with {@code getResult()}.
     *
     * @param errorMessage null to complete the copy, or a text that makes it fail
     * @throws PqException kind CALL_FAILED when the library reports failure
     */
    public final void putCopyEnd(String errorMessage) throws PqException {
        try {
            byte[] error = errorMessage == null ? null
                : PqText.cstring(errorMessage, "the error message");
            if (PqLibrary.checkedCode(putCopyEnd0(handle(), error)) != 1) {
                throw new PqException(PqException.CALL_FAILED,
                    "ending COPY failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Waits for the next row of a COPY TO STDOUT in progress.
     *
     * @return the row, or null when the copy is done (then call {@code getResult()})
     * @throws PqException kind CALL_FAILED when the library reports an error
     */
    public final byte[] getCopyData() throws PqException {
        try {
            return (byte[]) PqLibrary.checkedNullable(getCopyData0(handle()), ConnCopy.class);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native int putCopyData0(long handle, byte[] buffer, int offset, int length)
        throws PqException;

    private static native int putCopyEnd0(long handle, byte[] errorMessage) throws PqException;

    private static native Object getCopyData0(long handle) throws PqException;
}
