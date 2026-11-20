package org.stuntgres.testing;

import java.util.concurrent.locks.LockSupport;
import java.util.function.BooleanSupplier;

/** Bounded waits. Tests never sleep for a fixed time to synchronize. */
public final class Waits {
    private Waits() {
    }

    /**
     * Waits until a condition holds, checking it every few milliseconds.
     *
     * @param timeoutMillis the bound
     * @param what names the condition in the failure message
     * @param condition the condition
     * @throws AssertionError when the condition does not hold in time
     */
    public static void until(long timeoutMillis, String what, BooleanSupplier condition) {
        long deadline = System.nanoTime() + timeoutMillis * 1_000_000L;
        while (!condition.getAsBoolean()) {
            if (System.nanoTime() > deadline) {
                throw new AssertionError("timed out after " + timeoutMillis + " ms waiting for "
                    + what);
            }
            pause(5);
        }
    }

    /** One step of a bounded polling loop. */
    static void pause(long millis) {
        LockSupport.parkNanos(millis * 1_000_000L);
    }
}
