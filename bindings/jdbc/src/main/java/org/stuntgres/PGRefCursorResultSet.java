package org.stuntgres;

/**
 * The accessor that pgjdbc exposes on a result set it fetched from a ref cursor; the
 * cursor name is easier to read from the {@code refcursor} column with getString.
 */
public interface PGRefCursorResultSet {
    /**
     * Returns the name of the cursor this result set was fetched from.
     *
     * @return the cursor name, or null when this result set was not fetched from a cursor
     * @deprecated read the {@code refcursor} column with getString instead
     */
    @Deprecated
    String getRefCursor();
}