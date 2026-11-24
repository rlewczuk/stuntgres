package org.stuntgres.pq;

/** The native entry that runs a statement string and copies its last result. */
final class ResultCopy {
    private ResultCopy() {
    }

    /**
     * Runs a statement string as {@code PQexec} does and returns the copied result.
     *
     * @param handle a connection handle, not 0
     * @param sql the UTF-8 statement text without a zero byte
     * @return the last result, or the first error result
     * @throws PqException kind TOO_LARGE, OUT_OF_MEMORY or CALL_FAILED
     */
    static PqResult exec(long handle, byte[] sql) throws PqException {
        return PqLibrary.checkedRequired(exec0(handle, sql));
    }

    private static native PqResult exec0(long handle, byte[] sql) throws PqException;
}
