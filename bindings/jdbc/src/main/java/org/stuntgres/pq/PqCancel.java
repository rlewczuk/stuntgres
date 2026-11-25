package org.stuntgres.pq;

import java.lang.ref.Reference;
import java.util.concurrent.atomic.AtomicLong;

/**
 * A cancel handle of one connection. {@link #cancel()} may be called from any thread
 * while another thread uses the connection, and after the connection was closed.
 */
public final class PqCancel implements AutoCloseable {
    private static final class State implements Runnable {
        private final AtomicLong handle = new AtomicLong();

        @Override
        public void run() {
            retire(0);
        }

        private void retire(long uninstalled) {
            // A nonzero local can reach here only before the state is shared.
            long h = uninstalled != 0 ? uninstalled : handle.getAndSet(0);
            if (h != 0) {
                freeCancel0(h);
            }
        }
    }

    private final State state;
    private final Runnable release;

    private PqCancel(State state) {
        this.state = state;
        this.release = HandleRelease.register(this, state);
    }

    /**
     * Creates the cancel handle of a connection. Like every other call on a connection
     * it must not run while another thread uses that connection.
     *
     * @param connection an open connection
     * @return the handle
     * @throws PqException kind CLOSED or CALL_FAILED
     */
    public static PqCancel of(ConnBase connection) throws PqException {
        State state = new State();
        long uninstalled = 0;
        try {
            try {
                uninstalled = getCancel0(connection.handle());
            } finally {
                Reference.reachabilityFence(connection);
            }
            state.handle.set(PqLibrary.checkedHandle(uninstalled));
            uninstalled = 0;
            return new PqCancel(state);
        } catch (Throwable failure) {
            try {
                state.retire(uninstalled);
            } catch (Throwable ignored) {
                // An unexpected cleanup failure must not replace the initiating failure.
            }
            throw failure;
        }
    }

    /**
     * Asks the server to cancel the command the connection is running. Nothing happens
     * when no command is running.
     *
     * @throws PqException kind CLOSED after {@link #close()}; kind CALL_FAILED when the
     *         request could not be sent
     */
    public synchronized void cancel() throws PqException {
        try {
            long h = state.handle.get();
            if (h == 0) {
                throw new PqException(PqException.CLOSED, "the cancel handle is closed");
            }
            byte[] error = (byte[]) PqLibrary.checkedNullable(cancel0(h), PqCancel.class);
            if (error != null) {
                throw new PqException(PqException.CALL_FAILED, "the cancel request failed: "
                    + PqText.trimNewlines(PqText.decode(error, 0, error.length)));
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /** Frees the handle. Does nothing when already closed. */
    @Override
    public synchronized void close() {
        release.run();
    }

    private static native long getCancel0(long connection) throws PqException;

    private static native Object cancel0(long cancel);

    private static native void freeCancel0(long cancel);
}
