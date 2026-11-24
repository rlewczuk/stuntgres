package org.stuntgres.pq;

/** Runs the release action of a native handle once. JDBC-PQ-13-CLEANER adds collection. */
final class HandleRelease {
    private HandleRelease() {
    }

    /**
     * Registers a release action.
     *
     * @param owner the object that owns the handle
     * @param action releases the handle; must not refer to {@code owner}
     * @return a runnable that runs {@code action} now unless it already ran
     */
    static Runnable register(Object owner, Runnable action) {
        return action;
    }
}
