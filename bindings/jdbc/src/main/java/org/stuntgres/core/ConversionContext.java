package org.stuntgres.core;

import java.util.TimeZone;

/**
 * Immutable per-conversion settings: the default time zone, type lookup and connection
 * properties. The zone is defensively copied; the lookup service remains shared by identity.
 */
public final class ConversionContext {
    private final TimeZone defaultZone;
    private final TypeLookup types;
    private final boolean stringTypeUnspecified;
    private final boolean convertBooleanToNumeric;

    /**
     * Creates a context, snapshotting a non-null zone and retaining the supplied lookup.
     *
     * @param defaultZone the zone used for java.sql.Date, Time and Timestamp when no
     *        Calendar is given; the caller passes TimeZone.getDefault(); null is preserved
     * @param types the shared access to the server's types, or null
     * @param stringTypeUnspecified true for the connection property stringtype=unspecified:
     *        string parameters are sent without a type
     * @param convertBooleanToNumeric true for the connection property
     *        convertBooleanToNumeric=true: numeric getters read a boolean column as 1 or 0
     */
    public ConversionContext(TimeZone defaultZone, TypeLookup types,
            boolean stringTypeUnspecified, boolean convertBooleanToNumeric) {
        this.defaultZone = defaultZone == null ? null : (TimeZone) defaultZone.clone();
        this.types = types;
        this.stringTypeUnspecified = stringTypeUnspecified;
        this.convertBooleanToNumeric = convertBooleanToNumeric;
    }

    /**
     * Returns a defensive copy of the default time zone.
     *
     * @return a fresh copy of the constructor's zone snapshot, or null if none was supplied
     */
    public TimeZone defaultZone() {
        return defaultZone == null ? null : (TimeZone) defaultZone.clone();
    }

    /**
     * Returns the shared access to the server's types without copying it.
     *
     * @return the exact lookup given to the constructor, including null
     */
    public TypeLookup types() {
        return types;
    }

    /**
     * Tells whether string parameters are sent without a type.
     *
     * @return the constructor argument
     */
    public boolean stringTypeUnspecified() {
        return stringTypeUnspecified;
    }

    /**
     * Tells whether numeric getters read a boolean column as 1 or 0.
     *
     * @return the constructor argument
     */
    public boolean convertBooleanToNumeric() {
        return convertBooleanToNumeric;
    }
}
