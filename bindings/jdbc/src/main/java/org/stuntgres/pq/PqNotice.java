package org.stuntgres.pq;

/** A notice or warning the server sent. Immutable. */
public final class PqNotice {
    private final byte[] fields;
    private final String message;

    /** Built from the packed fields and the formatted message the shim queued. */
    PqNotice(byte[] fields, byte[] message) {
        this.fields = fields;
        this.message = PqText.trimNewlines(PqText.decode(message, 0, message.length));
    }

    /**
     * Returns a field of the notice.
     *
     * @param code a constant of {@link DiagField}
     * @return the value, or null when the field is absent
     */
    public String field(int code) {
        return PqText.field(fields, code);
    }

    /**
     * Returns the notice as the library formats it.
     *
     * @return for example {@code "NOTICE:  hello"}
     */
    public String message() {
        return message;
    }

    @Override
    public String toString() {
        return message;
    }
}
