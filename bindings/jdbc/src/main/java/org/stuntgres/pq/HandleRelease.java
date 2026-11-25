package org.stuntgres.pq;

import java.lang.ref.Cleaner;

/** Runs the release action of a native handle once: on close, or when its owner is collected. */
final class HandleRelease {
    private static final Cleaner CLEANER = Cleaner.create();

    private HandleRelease() {
    }

    /**
     * Registers a release action.
     *
     * @param owner the object whose collection triggers the action
     * @param action releases the handle; must not refer to {@code owner}
     * @return a runnable that runs {@code action} now unless it already ran
     */
    static Runnable register(Object owner, Runnable action) {
        Cleaner.Cleanable cleanable = CLEANER.register(owner, action);
        return cleanable::clean;
    }
}
