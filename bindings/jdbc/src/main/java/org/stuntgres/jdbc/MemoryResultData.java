package org.stuntgres.jdbc;

import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Objects;

/** Owns a snapshot of text rows and column descriptors built in memory. */
final class MemoryResultData implements ResultData {
    private final String[] names;
    private final int[] typeOids;
    private final String[][] rows;

    MemoryResultData(String[] names, int[] typeOids, List<String[]> rows) {
        this.names = names.clone();
        this.typeOids = typeOids.clone();
        this.rows = new String[rows.size()][];
        int index = 0;
        for (String[] row : rows) {
            this.rows[index++] = row.clone();
        }
    }

    /** {@inheritDoc} */
    @Override
    public int rowCount() {
        return rows.length;
    }

    /** {@inheritDoc} */
    @Override
    public int columnCount() {
        return names.length;
    }

    /** {@inheritDoc} */
    @Override
    public String name(int column) {
        return names[column];
    }

    /** {@inheritDoc} */
    @Override
    public int typeOid(int column) {
        return typeOids[column];
    }

    /** {@inheritDoc} */
    @Override
    public int typeModifier(int column) {
        Objects.checkIndex(column, names.length);
        return -1;
    }

    /** {@inheritDoc} */
    @Override
    public int tableOid(int column) {
        Objects.checkIndex(column, names.length);
        return 0;
    }

    /** {@inheritDoc} */
    @Override
    public int tableColumn(int column) {
        Objects.checkIndex(column, names.length);
        return 0;
    }

    /** {@inheritDoc} */
    @Override
    public boolean isNull(int row, int column) {
        return cell(row, column) == null;
    }

    /** {@inheritDoc} */
    @Override
    public String string(int row, int column) {
        return cell(row, column);
    }

    /** {@inheritDoc} */
    @Override
    public byte[] bytes(int row, int column) {
        String value = cell(row, column);
        return value == null ? null : value.getBytes(StandardCharsets.UTF_8);
    }

    private String cell(int row, int column) {
        return rows[row][column];
    }
}
