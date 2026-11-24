package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.concurrent.atomic.AtomicLong;

/**
 * A connection handle with its life cycle and status accessors. One thread at a time
 * may use a connection; the methods take no lock.
 */
public abstract class ConnBase implements AutoCloseable {
    /** Owns the native handle; shared with the release action, never with the owner. */
    private static final class State implements Runnable {
        private final AtomicLong handle;

        State(long handle) {
            this.handle = new AtomicLong(handle);
        }

        @Override
        public void run() {
            long h = handle.getAndSet(0);
            if (h != 0) {
                finish0(h);
            }
        }
    }

    private final State state;
    private final Runnable release;

    ConnBase(long handle) {
        this(handle, null);
    }

    ConnBase(long handle, OutOfMemoryError stateAllocationFailure) {
        State next = null;
        try {
            if (stateAllocationFailure != null) {
                throw stateAllocationFailure;
            }
            next = new State(handle);
            this.state = next;
            this.release = HandleRelease.register(this, next);
        } catch (Throwable failure) {
            try {
                if (next == null) {
                    finish0(handle);
                } else {
                    next.run();
                }
            } catch (Throwable ignored) {
                // An unexpected cleanup failure must not replace the initiating failure.
            }
            throw failure;
        }
    }

    /**
     * Opens a native connection and returns its handle.
     * A valid wait result may be processed after the polling budget because of poll
     * granularity or scheduling. The budget does not preempt blocking library work.
     *
     * @param conninfo the libpq connection string
     * @param timeoutMillis a positive polling budget in milliseconds after
     *        {@code connectStart}; zero or negative means no polling limit
     * @return the handle of a connection with status OK
     * @throws PqException kind CONNECT_FAILED with the library's message,
     *         {@code "timeout expired"} or {@code "connection poll failed"}; also a
     *         load failure or a shim failure. Pending throwables propagate unchanged,
     *         never remapped by kind.
     */
    static long open(String conninfo, long timeoutMillis) throws PqException {
        NativeLoader.ensureLoaded();
        long handle = PqLibrary.checkedHandle(
            connect0(PqText.cstring(conninfo, "the connection string"),
                Math.max(timeoutMillis, 0)));
        boolean ok = false;
        try {
            if (PqLibrary.checkedNonnegative(status0(handle)) != ConnStatus.OK) {
                byte[] message = PqLibrary.checkedRequired(errorMessage0(handle));
                throw new PqException(PqException.CONNECT_FAILED,
                    PqText.trimNewlines(PqText.decode(message, 0, message.length)));
            }
            ok = true;
            return handle;
        } finally {
            if (!ok) {
                finish0(handle);
            }
        }
    }

    /**
     * Returns the native handle for a call.
     *
     * @return the handle, never 0
     * @throws PqException kind CLOSED after {@link #close()}
     */
    final long handle() throws PqException {
        long h = state.handle.get();
        if (h == 0) {
            throw new PqException(PqException.CLOSED, "the connection is closed");
        }
        return h;
    }

    /**
     * Tells whether {@link #close()} was called.
     *
     * @return true when closed
     */
    public final boolean isClosed() {
        return state.handle.get() == 0;
    }

    /** Ends the session and frees the native connection. Does nothing when already closed. */
    @Override
    public final void close() {
        release.run();
    }

    /**
     * Returns the connection status.
     *
     * @return a constant of {@link ConnStatus}
     * @throws PqException kind CLOSED
     */
    public final int status() throws PqException {
        try {
            return PqLibrary.checkedNonnegative(status0(handle()));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the message of the most recent failed operation on this connection.
     *
     * @return the message without trailing line feeds; empty when there is none
     * @throws PqException kind CLOSED
     */
    public final String errorMessage() throws PqException {
        try {
            byte[] message = PqLibrary.checkedRequired(errorMessage0(handle()));
            return PqText.trimNewlines(PqText.decode(message, 0, message.length));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native long connect0(byte[] conninfo, long timeoutMillis)
        throws PqException;

    private static native void finish0(long handle);

    private static native int status0(long handle) throws PqException;

    private static native byte[] errorMessage0(long handle) throws PqException;
}
