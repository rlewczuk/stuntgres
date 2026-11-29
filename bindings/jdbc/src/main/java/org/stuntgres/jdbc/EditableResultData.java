package org.stuntgres.jdbc;

import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Objects;

/**
 * A mutable text copy of a result set's rows and column descriptors, used after the first
 * row change. Row and column indexes are zero-based; an out-of-range index throws
 * {@link IndexOutOfBoundsException}. A values array whose length differs from the column
 * count throws {@link IllegalArgumentException}. The caller holds the connection lock;
 * this class takes no lock.
 */
final class EditableResultData implements ResultData {
    private final String[] names;
    private final int[] typeOids;
    private final int[] typeModifiers;
    private final int[] tableOids;
    private final int[] tableColumns;
    private final ArrayList<String[]> rows = new ArrayList<>();

    /**
     * Copies every descriptor and every cell from {@code source}.
     *
     * @param source the data to copy
     */
    EditableResultData(ResultData source) {
        int columns = source.columnCount();
        names = new String[columns];
        typeOids = new int[columns];
        typeModifiers = new int[columns];
        tableOids = new int[columns];
        tableColumns = new int[columns];
        for (int column = 0; column < columns; column++) {
            names[column] = source.name(column);
            typeOids[column] = source.typeOid(column);
            typeModifiers[column] = source.typeModifier(column);
            tableOids[column] = source.tableOid(column);
            tableColumns[column] = source.tableColumn(column);
        }
        int count = source.rowCount();
        for (int row = 0; row < count; row++) {
            String[] values = new String[columns];
            for (int column = 0; column < columns; column++) {
                values[column] = source.string(row, column);
            }
            rows.add(values);
        }
    }

    /**
     * Replaces the cells of one row.
     *
     * @param row the zero-based row index
     * @param values the new cells, one per column; null is SQL NULL
     */
    void setRow(int row, String[] values) {
        Objects.checkIndex(row, rows.size());
        rows.set(row, checked(values));
    }

    /**
     * Appends one row.
     *
     * @param values the cells, one per column; null is SQL NULL
     */
    void addRow(String[] values) {
        rows.add(checked(values));
    }

    /**
     * Removes one row and shifts the following rows down.
     *
     * @param row the zero-based row index
     */
    void removeRow(int row) {
        Objects.checkIndex(row, rows.size());
        rows.remove(row);
    }

    private String[] checked(String[] values) {
        if (values.length != names.length) {
            throw new IllegalArgumentException(
                    "A row must have exactly " + names.length + " values.");
        }
        return values.clone();
    }

    /** {@inheritDoc} */
    @Override
    public int rowCount() {
        return rows.size();
    }

    /** {@inheritDoc} */
    @Override
    public int columnCount() {
        return names.length;
    }

    /** {@inheritDoc} */
    @Override
    public String name(int column) {
        Objects.checkIndex(column, names.length);
        return names[column];
    }

    /** {@inheritDoc} */
    @Override
    public int typeOid(int column) {
        Objects.checkIndex(column, names.length);
        return typeOids[column];
    }

    /** {@inheritDoc} */
    @Override
    public int typeModifier(int column) {
        Objects.checkIndex(column, names.length);
        return typeModifiers[column];
    }

    /** {@inheritDoc} */
    @Override
    public int tableOid(int column) {
        Objects.checkIndex(column, names.length);
        return tableOids[column];
    }

    /** {@inheritDoc} */
    @Override
    public int tableColumn(int column) {
        Objects.checkIndex(column, names.length);
        return tableColumns[column];
    }

    /** {@inheritDoc} */
    @Override
    public boolean isNull(int row, int column) {
        return string(row, column) == null;
    }

    /** {@inheritDoc} */
    @Override
    public String string(int row, int column) {
        Objects.checkIndex(row, rows.size());
        Objects.checkIndex(column, names.length);
        return rows.get(row)[column];
    }

    /** {@inheritDoc} */
    @Override
    public byte[] bytes(int row, int column) {
        String value = string(row, column);
        return value == null ? null : value.getBytes(StandardCharsets.UTF_8);
    }
}