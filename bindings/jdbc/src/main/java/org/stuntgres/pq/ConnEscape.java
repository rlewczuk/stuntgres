package org.stuntgres.pq;

import java.lang.ref.Reference;

/** Escaping and the client encoding. */
public abstract class ConnEscape extends ConnCopy {
    ConnEscape(long handle) {
        super(handle);
    }

    /**
     * Quotes text as an SQL string literal, with the surrounding quotes.
     *
     * @param text the text
     * @return the literal, for example {@code 'it''s'}
     * @throws PqException kind BAD_ARGUMENT for a NUL character, CALL_FAILED otherwise
     */
    public final String escapeLiteral(String text) throws PqException {
        try {
            byte[] out = PqLibrary.checkedRequired(
                escapeLiteral0(handle(), PqText.cstring(text, "the text")));
            return PqText.decode(out, 0, out.length);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Quotes text as an SQL identifier, with the surrounding double quotes.
     *
     * @param text the identifier
     * @return the quoted identifier, for example {@code "a""b"}
     * @throws PqException kind BAD_ARGUMENT for a NUL character, CALL_FAILED otherwise
     */
    public final String escapeIdentifier(String text) throws PqException {
        try {
            byte[] out = PqLibrary.checkedRequired(
                escapeIdentifier0(handle(), PqText.cstring(text, "the identifier")));
            return PqText.decode(out, 0, out.length);
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    /**
     * Returns the client encoding the server reports.
     *
     * @return for example {@code "UTF8"}
     * @throws PqException kind CLOSED
     */
    public final String clientEncoding() throws PqException {
        return parameterStatus("client_encoding");
    }

    /**
     * Changes the client encoding of the session.
     *
     * @param name an encoding name, for example {@code "UTF8"}
     * @throws PqException kind CALL_FAILED when the server rejects the name
     */
    public final void setClientEncoding(String name) throws PqException {
        try {
            if (PqLibrary.checkedCode(
                    setClientEncoding0(handle(), PqText.cstring(name, "the encoding name"))) != 0) {
                throw new PqException(PqException.CALL_FAILED,
                    "setting the client encoding failed: " + errorMessage());
            }
        } finally {
            Reference.reachabilityFence(this);
        }
    }

    private static native byte[] escapeLiteral0(long handle, byte[] text) throws PqException;

    private static native byte[] escapeIdentifier0(long handle, byte[] text) throws PqException;

    private static native int setClientEncoding0(long handle, byte[] name) throws PqException;
}
