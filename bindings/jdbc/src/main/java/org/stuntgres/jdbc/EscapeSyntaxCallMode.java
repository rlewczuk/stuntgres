package org.stuntgres.jdbc;

/** Modes for translating JDBC call escapes into PostgreSQL statements. */
public enum EscapeSyntaxCallMode {
    SELECT("select"),
    CALL_IF_NO_RETURN("callIfNoReturn"),
    CALL("call");

    private final String value;

    EscapeSyntaxCallMode(String value) {
        this.value = value;
    }

    /** Returns the canonical property value for this mode. */
    public String value() {
        return value;
    }

    /** Returns the exact matching mode, or SELECT for null or unrecognised text. */
    public static EscapeSyntaxCallMode of(String mode) {
        if (CALL_IF_NO_RETURN.value.equals(mode)) {
            return CALL_IF_NO_RETURN;
        }
        if (CALL.value.equals(mode)) {
            return CALL;
        }
        return SELECT;
    }
}
