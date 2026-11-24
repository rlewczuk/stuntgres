package org.stuntgres.jdbc;

/**
 * Row values and column descriptors shared by a result set and its metadata.
 * Row and column indexes are zero-based; an out-of-range index causes
 * {@link IndexOutOfBoundsException}.
 */
interface ResultData {
    /** Returns the number of rows. */
    int rowCount();

    /** Returns the number of columns. */
    int columnCount();

    /** Returns the column name. */
    String name(int column);

    /** Returns the column's type OID. */
    int typeOid(int column);

    /** Returns the column's type modifier. */
    int typeModifier(int column);

    /** Returns the source table OID, or zero for a non-table column. */
    int tableOid(int column);

    /** Returns the source attribute number, or zero for a non-table column. */
    int tableColumn(int column);

    /** Returns whether the value is SQL NULL. */
    boolean isNull(int row, int column);

    /** Returns the value's text, or Java {@code null} for SQL NULL. */
    String string(int row, int column);

    /**
     * Returns UTF-8 text bytes, not binary wire-format bytes, or Java {@code null} for SQL NULL.
     */
    byte[] bytes(int row, int column);
}
