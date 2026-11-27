package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;

/** Notifications of LISTEN and NOTIFY. */
public abstract class ConnNotify extends ConnPrepared {
    ConnNotify(long handle) {
        super(handle);
    }

    /**
     * Consumes input and returns the notifications that have arrived. If that first
     * intake finds none, waits for the first notification unless the timeout is zero.
     * The wait is subject to clock and syscall granularity. A valid readiness event
     * already returned by the wait is processed even if the budget has elapsed, so
     * the timeout is not a hard limit on the duration of this method.
     *
     * @param timeoutMillis 0 to return after the initial intake, a positive number
     *        to budget that many milliseconds after an empty initial intake, or a
     *        negative number to wait without limit
     * @return the notifications in arrival order; empty only on a zero-timeout miss
     *         or expiry of a positive wait, not on unrelated readiness or failure
     * @throws PqException kind CLOSED or CALL_FAILED
     */
    public final List<PqNotification> notifies(long timeoutMillis) throws PqException {
        try {
            PqNotification[] found = PqLibrary.checkedRequired(notifies0(handle(), timeoutMillis));
            return found.length == 0 ? Collections.emptyList() : Arrays.asList(found);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native PqNotification[] notifies0(long handle, long timeoutMillis)
        throws PqException;
}
