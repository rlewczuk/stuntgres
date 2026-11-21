package org.stuntgres.jdbc;

import java.util.Objects;

/** Automatic savepoint policies reported by the driver. */
public enum AutoSave {
    NEVER("never"),
    ALWAYS("always"),
    CONSERVATIVE("conservative");

    private final String value;

    AutoSave(String value) {
        this.value = value;
    }

    /** Returns the canonical property value for this policy. */
    public String value() {
        return value;
    }

    /**
     * Finds a policy by its canonical value, ignoring case without using the default locale.
     *
     * @throws IllegalArgumentException if the value does not name a policy
     * @throws NullPointerException if value is null
     */
    public static AutoSave of(String value) {
        Objects.requireNonNull(value, "value");
        if (NEVER.value.equalsIgnoreCase(value)) {
            return NEVER;
        }
        if (ALWAYS.value.equalsIgnoreCase(value)) {
            return ALWAYS;
        }
        if (CONSERVATIVE.value.equalsIgnoreCase(value)) {
            return CONSERVATIVE;
        }
        throw new IllegalArgumentException("Unknown autosave mode: " + value);
    }
}
