package org.stuntgres.pq;

/**
 * One session of the target library. Its methods come from the chain of base classes
 * {@link ConnBase}, {@link ConnNotices}, {@link ConnExec}, {@link ConnPrepared},
 * {@link ConnNotify}, {@link ConnCopy} and {@link ConnEscape}.
 */
public final class PqConnection extends ConnEscape {
    private PqConnection(long handle) {
        super(handle);
    }

    /**
     * Opens a session. The native libraries are loaded by the first call.
     * There is no polling time limit.
     *
     * @param conninfo a libpq connection string
     * @return a connection with status OK
     * @throws PqException kind CONNECT_FAILED with the library's message when the
     *         attempt fails, or {@code "connection poll failed"} on a polling
     *         infrastructure failure; the kinds of {@link NativeLoader#ensureLoaded()}
     *         otherwise
     */
    public static PqConnection connect(String conninfo) throws PqException {
        return new PqConnection(ConnBase.open(conninfo, 0));
    }

    /**
     * Opens a session with an optional polling budget. A valid wait result may be
     * processed after the budget because of poll granularity or scheduling. The
     * budget does not preempt blocking library work.
     *
     * @param conninfo a libpq connection string
     * @param timeoutMillis a positive polling budget in milliseconds after
     *        {@code connectStart}; zero or negative means no polling limit
     * @return a connection with status OK
     * @throws PqException as {@link #connect(String)}; kind CONNECT_FAILED with the
     *         message {@code "timeout expired"} when the polling budget is exhausted
     */
    public static PqConnection connect(String conninfo, long timeoutMillis) throws PqException {
        return new PqConnection(ConnBase.open(conninfo, timeoutMillis));
    }
}
