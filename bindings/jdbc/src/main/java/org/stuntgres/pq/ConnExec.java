package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.ArrayList;
import java.util.List;

/** Simple and parameterized execution. */
public abstract class ConnExec extends ConnNotices {
    ConnExec(long handle) {
        super(handle);
    }

    /**
     * Runs a statement string and returns its last result, as {@code PQexec} does.
     *
     * @param sql one or more statements
     * @return the last result, or the first error result
     * @throws PqException kind CLOSED, BAD_ARGUMENT, TOO_LARGE or CALL_FAILED
     */
    public final PqResult exec(String sql) throws PqException {
        try {
            return ResultCopy.exec(handle(), PqText.cstring(sql, "the statement"));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Sends a statement string without waiting for results; collect them with
     * {@link #getResult()} until it returns null.
     *
     * @param sql one or more statements
     * @throws PqException kind CALL_FAILED when the library refuses the command
     */
    public final void sendQuery(String sql) throws PqException {
        try {
            long h = handle();
            if (PqLibrary.checkedNonnegative(
                    sendQuery0(h, PqText.cstring(sql, "the statement"))) == 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "sending the statement failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Waits for the next result of the command in progress.
     *
     * @return the result, or null when the command is complete
     * @throws PqException kind CLOSED or TOO_LARGE
     */
    public final PqResult getResult() throws PqException {
        try {
            return (PqResult) PqLibrary.checkedNullable(getResult0(handle()), ConnExec.class);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Runs a statement string and returns every result, one per statement. Collection
     * stops after a result whose status is COPY_IN, COPY_OUT or COPY_BOTH: the caller
     * then performs the copy and calls {@link #getResult()} for the remaining results.
     *
     * @param sql one or more statements
     * @return the results in order; never empty for a non-empty statement string
     * @throws PqException as {@link #sendQuery(String)} and {@link #getResult()}
     */
    public final List<PqResult> execAll(String sql) throws PqException {
        sendQuery(sql);
        List<PqResult> results = new ArrayList<>();
        for (;;) {
            PqResult result = getResult();
            if (result == null) {
                return results;
            }
            results.add(result);
            int status = result.status();
            if (status == ExecStatus.COPY_IN || status == ExecStatus.COPY_OUT
                    || status == ExecStatus.COPY_BOTH) {
                return results;
            }
        }
    }

    private static native int sendQuery0(long handle, byte[] sql) throws PqException;

    private static native Object getResult0(long handle) throws PqException;
}
