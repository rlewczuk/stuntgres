package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Result status values of the library ({@code SPQExecStatusType}). */
public final class ExecStatus {
    /** The statement string was empty. */
    @Native public static final int EMPTY_QUERY = 0;
    /** A command that returns no rows completed. */
    @Native public static final int COMMAND_OK = 1;
    /** A command that returns rows completed. */
    @Native public static final int TUPLES_OK = 2;
    /** Copy out of the server has started. */
    @Native public static final int COPY_OUT = 3;
    /** Copy into the server has started. */
    @Native public static final int COPY_IN = 4;
    /** The server's response was not understood. */
    @Native public static final int BAD_RESPONSE = 5;
    /** A notice or warning. */
    @Native public static final int NONFATAL_ERROR = 6;
    /** The command failed. */
    @Native public static final int FATAL_ERROR = 7;
    /** Copy in both directions has started. */
    @Native public static final int COPY_BOTH = 8;
    /** One row of a result fetched in single-row mode. */
    @Native public static final int SINGLE_TUPLE = 9;
    /** Pipeline synchronization point. */
    @Native public static final int PIPELINE_SYNC = 10;
    /** A command skipped because the pipeline was aborted. */
    @Native public static final int PIPELINE_ABORTED = 11;
    /** A chunk of rows of a result fetched in chunked mode. */
    @Native public static final int TUPLES_CHUNK = 12;

    private static final String[] NAMES = {
        "PGRES_EMPTY_QUERY", "PGRES_COMMAND_OK", "PGRES_TUPLES_OK", "PGRES_COPY_OUT",
        "PGRES_COPY_IN", "PGRES_BAD_RESPONSE", "PGRES_NONFATAL_ERROR", "PGRES_FATAL_ERROR",
        "PGRES_COPY_BOTH", "PGRES_SINGLE_TUPLE", "PGRES_PIPELINE_SYNC",
        "PGRES_PIPELINE_ABORTED", "PGRES_TUPLES_CHUNK",
    };

    private ExecStatus() {
    }

    /**
     * Returns the libpq name of a status value.
     *
     * @param status a status value
     * @return for example {@code "PGRES_TUPLES_OK"}; {@code "PGRES_<n>"} for an unknown value
     */
    public static String name(int status) {
        return status >= 0 && status < NAMES.length ? NAMES[status] : "PGRES_" + status;
    }
}
