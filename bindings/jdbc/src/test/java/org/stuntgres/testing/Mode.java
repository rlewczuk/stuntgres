package org.stuntgres.testing;

import java.util.Locale;

/** The test mode of the run: the value of {@code make check MODE=...}. */
public enum Mode {
    /** No database and no real target library. */
    UNIT,
    /** pgjdbc against PostgreSQL 18.6. */
    REFERENCE,
    /** This driver through libpq 18 against PostgreSQL 18.6. */
    ORACLE,
    /** This driver through libpq 18 against the stuntgres wire server. */
    SERVER,
    /** This driver through libspq. */
    NATIVE;

    /**
     * Returns the mode of this JVM (system property {@code stuntgres.test.mode}).
     *
     * @return the mode; UNIT when the property is absent
     */
    public static Mode current() {
        return valueOf(System.getProperty("stuntgres.test.mode", "unit").toUpperCase(Locale.ROOT));
    }
}
