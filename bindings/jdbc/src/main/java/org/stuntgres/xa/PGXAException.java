package org.stuntgres.xa;

import javax.transaction.xa.XAException;

/** A driver-raised XA failure carrying an XA error code. */
public class PGXAException extends XAException {
    private static final long serialVersionUID = 1L;

    PGXAException(String message, int errorCode) {
        super(message);
        this.errorCode = errorCode;
    }

    PGXAException(String message, Throwable cause, int errorCode) {
        this(message, errorCode);
        super.initCause(cause);
    }

    PGXAException(Throwable cause, int errorCode) {
        this(null, cause, errorCode);
    }
}
