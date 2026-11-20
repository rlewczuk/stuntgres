package org.stuntgres.pq;

import java.lang.annotation.Native;

/**
 * A failure of the native boundary itself. Errors the server reports for a statement
 * are not exceptions at this level: they are {@link PqResult} objects with error fields.
 */
public final class PqException extends Exception {
    /** No native library is loaded. */
    @Native public static final int NOT_LOADED = 1;
    /** The native library could not be found or loaded. */
    @Native public static final int LOAD_FAILED = 2;
    /** The platform is not supported. */
    @Native public static final int UNSUPPORTED_PLATFORM = 3;
    /** Native memory is exhausted. */
    @Native public static final int OUT_OF_MEMORY = 4;
    /** The connection or handle is closed. */
    @Native public static final int CLOSED = 5;
    /** An argument cannot be passed to the library. */
    @Native public static final int BAD_ARGUMENT = 6;
    /** A value or result does not fit in a Java array. */
    @Native public static final int TOO_LARGE = 7;
    /** A library function reported failure without a result. */
    @Native public static final int CALL_FAILED = 8;
    /** The connection attempt failed. */
    public static final int CONNECT_FAILED = 9;
    /** The loaded library lacks an optional function. */
    public static final int UNSUPPORTED = 10;

    private static final long serialVersionUID = 1L;

    private final int kind;

    /**
     * Creates an exception.
     *
     * @param kind one of the constants of this class
     * @param message the message
     */
    public PqException(int kind, String message) {
        super(message);
        this.kind = kind;
    }

    /**
     * Creates an exception with a cause.
     *
     * @param kind one of the constants of this class
     * @param message the message
     * @param cause the cause
     */
    public PqException(int kind, String message, Throwable cause) {
        super(message, cause);
        this.kind = kind;
    }

    /** Called by the shim: the message arrives as UTF-8 bytes. */
    PqException(int kind, byte[] utf8Message) {
        this(kind, PqText.decode(utf8Message, 0, utf8Message.length));
    }

    /**
     * Returns the kind of failure.
     *
     * @return one of the constants of this class
     */
    public int kind() {
        return kind;
    }
}
