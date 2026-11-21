package org.stuntgres.jdbc;

/** Query execution preferences reported by the driver. */
public enum PreferQueryMode {
    SIMPLE("simple"),
    EXTENDED_FOR_PREPARED("extendedForPrepared"),
    EXTENDED("extended"),
    EXTENDED_CACHE_EVERYTHING("extendedCacheEverything");

    private final String value;

    PreferQueryMode(String value) {
        this.value = value;
    }

    /** Returns the canonical property value for this preference. */
    public String value() {
        return value;
    }

    /** Returns the exact matching preference, or EXTENDED for null or unrecognised text. */
    public static PreferQueryMode of(String value) {
        if (SIMPLE.value.equals(value)) {
            return SIMPLE;
        }
        if (EXTENDED_FOR_PREPARED.value.equals(value)) {
            return EXTENDED_FOR_PREPARED;
        }
        if (EXTENDED_CACHE_EVERYTHING.value.equals(value)) {
            return EXTENDED_CACHE_EVERYTHING;
        }
        return EXTENDED;
    }
}
