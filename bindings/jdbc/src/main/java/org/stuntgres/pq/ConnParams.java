package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Execution of one statement with parameters. */
public abstract class ConnParams extends ConnExec {
    ConnParams(long handle) {
        super(handle);
    }

    /**
     * Runs one statement with parameters. Results arrive in text format.
     *
     * @param sql one statement with {@code $1}, {@code $2}, ... placeholders
     * @param paramTypes the type OID of each parameter (0 lets the server decide), or
     *        null for all zero
     * @param paramValues the bytes of each parameter; a null element is SQL NULL
     * @param paramFormats the format of each parameter (0 text, 1 binary), or null for
     *        all text
     * @return the result
     * @throws PqException kind BAD_ARGUMENT when the arrays differ in length, there are
     *         more than 65535 parameters, a format is neither 0 nor 1 or a text-format
     *         value contains a zero byte
     */
    public final PqResult execParams(String sql, int[] paramTypes, byte[][] paramValues,
            int[] paramFormats) throws PqException {
        try {
            checkParams(paramTypes, paramValues, paramFormats);
            return PqLibrary.checkedRequired(execParams0(handle(),
                PqText.cstring(sql, "the statement"), paramTypes, paramValues, paramFormats));
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /** Validates parameter arrays before they cross the boundary. */
    static void checkParams(int[] paramTypes, byte[][] paramValues, int[] paramFormats)
            throws PqException {
        if (paramValues.length > 65535) {
            throw new PqException(PqException.BAD_ARGUMENT,
                "too many parameters: " + paramValues.length + " (the limit is 65535)");
        }
        if (paramTypes != null && paramTypes.length != paramValues.length) {
            throw new PqException(PqException.BAD_ARGUMENT,
                "got " + paramTypes.length + " parameter types for " + paramValues.length
                    + " values");
        }
        if (paramFormats != null && paramFormats.length != paramValues.length) {
            throw new PqException(PqException.BAD_ARGUMENT,
                "got " + paramFormats.length + " parameter formats for " + paramValues.length
                    + " values");
        }
        for (int i = 0; i < paramValues.length; i++) {
            int format = paramFormats == null ? 0 : paramFormats[i];
            if (format != 0 && format != 1) {
                throw new PqException(PqException.BAD_ARGUMENT,
                    "parameter $" + (i + 1) + " has format " + format + " (0 or 1 expected)");
            }
            if (format == 0 && paramValues[i] != null) {
                PqText.checkNoNul(paramValues[i], "parameter $" + (i + 1));
            }
        }
    }

    private static native PqResult execParams0(long handle, byte[] sql, int[] paramTypes,
        byte[][] paramValues, int[] paramFormats) throws PqException;
}
