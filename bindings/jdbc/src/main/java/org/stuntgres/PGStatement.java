package org.stuntgres;

import java.sql.SQLException;

/** Stuntgres-specific extensions available on statements and prepared statements. */
public interface PGStatement {
    /** Millisecond value representing positive date or timestamp infinity. */
    long DATE_POSITIVE_INFINITY = 9223372036825200000L;

    /** Millisecond value representing negative date or timestamp infinity. */
    long DATE_NEGATIVE_INFINITY = -9223372036832400000L;

    /** Alternate millisecond value representing positive date or timestamp infinity. */
    long DATE_POSITIVE_SMALLER_INFINITY = 185543533774800000L;

    /** Alternate millisecond value representing negative date or timestamp infinity. */
    long DATE_NEGATIVE_SMALLER_INFINITY = -185543533774800000L;

    /**
     * Returns the last command's OID if a command result is current.
     *
     * @return the retained command OID, {@code -1} for a row result, or {@code 0}
     *         if there is no current result or the command has no OID
     * @throws SQLException if the statement or connection is closed
     */
    long getLastOID() throws SQLException;

    /**
     * Stores the legacy flag on this statement, independently of the prepare threshold.
     *
     * @param flag the flag to store
     * @deprecated This compatibility flag does not control server preparation.
     */
    @Deprecated
    void setUseServerPrepare(boolean flag) throws SQLException;

    /**
     * Returns the stored legacy flag, initially {@code false}.
     *
     * @return the stored flag
     * @deprecated This compatibility flag does not indicate server preparation.
     */
    @Deprecated
    boolean isUseServerPrepare();

    /**
     * Stores a prepare threshold on this statement without changing execution.
     *
     * @param threshold the threshold to store
     */
    void setPrepareThreshold(int threshold) throws SQLException;

    /**
     * Returns the prepare threshold, initially the value captured at connection open.
     *
     * @return the stored prepare threshold
     */
    int getPrepareThreshold();

    /**
     * Stores an adaptive fetch flag on this statement without changing execution.
     *
     * @param adaptiveFetch the flag to store
     */
    void setAdaptiveFetch(boolean adaptiveFetch);

    /**
     * Returns the adaptive fetch flag, initially the value captured at connection open.
     *
     * @return the stored adaptive fetch flag
     */
    boolean getAdaptiveFetch();
}
