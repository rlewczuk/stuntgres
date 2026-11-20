package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Transaction status values of the library ({@code SPGTransactionStatusType}). */
public final class TransactionStatus {
    /** Idle, not in a transaction block. */
    @Native public static final int IDLE = 0;
    /** A command is in progress. */
    @Native public static final int ACTIVE = 1;
    /** Idle, in a transaction block. */
    @Native public static final int INTRANS = 2;
    /** Idle, in a failed transaction block. */
    @Native public static final int INERROR = 3;
    /** The connection is bad. */
    @Native public static final int UNKNOWN = 4;

    private static final String[] NAMES = {
        "PQTRANS_IDLE", "PQTRANS_ACTIVE", "PQTRANS_INTRANS", "PQTRANS_INERROR", "PQTRANS_UNKNOWN",
    };

    private TransactionStatus() {
    }

    /**
     * Returns the libpq name of a status value.
     *
     * @param status a status value
     * @return for example {@code "PQTRANS_IDLE"}; {@code "PQTRANS_<n>"} for an unknown value
     */
    public static String name(int status) {
        return status >= 0 && status < NAMES.length ? NAMES[status] : "PQTRANS_" + status;
    }
}
