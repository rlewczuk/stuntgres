package org.stuntgres.jdbc;

import java.util.List;
import java.util.Objects;
import org.stuntgres.pq.PqResult;

/** Views immutable pq text results in row order, with descriptors from the first part. */
final class PqResultData implements ResultData {
    private final PqResult first;
    // Only multipart views need an array of parts and their cumulative row counts.
    private final PqResult[] parts;
    private final int[] rowEnds;

    PqResultData(PqResult result) {
        first = result;
        parts = null;
        rowEnds = null;
    }

    PqResultData(List<PqResult> parts) {
        int size = parts.size();
        if (size < 2) {
            first = size == 0 ? null : parts.get(0);
            this.parts = null;
            rowEnds = null;
        } else {
            this.parts = parts.toArray(new PqResult[size]);
            first = this.parts[0];
            rowEnds = new int[size];
            int end = 0;
            for (int i = 0; i < size; i++) {
                end += this.parts[i].rowCount();
                rowEnds[i] = end;
            }
        }
    }

    /** {@inheritDoc} */
    @Override
    public int rowCount() {
        if (rowEnds != null) {
            return rowEnds[rowEnds.length - 1];
        }
        return first == null ? 0 : first.rowCount();
    }

    /** {@inheritDoc} */
    @Override
    public int columnCount() {
        return first == null ? 0 : first.columnCount();
    }

    /** {@inheritDoc} */
    @Override
    public String name(int column) {
        return firstPart().fieldName(column);
    }

    /** {@inheritDoc} */
    @Override
    public int typeOid(int column) {
        return firstPart().typeOid(column);
    }

    /** {@inheritDoc} */
    @Override
    public int typeModifier(int column) {
        return firstPart().typeModifier(column);
    }

    /** {@inheritDoc} */
    @Override
    public int tableOid(int column) {
        return firstPart().tableOid(column);
    }

    /** {@inheritDoc} */
    @Override
    public int tableColumn(int column) {
        return firstPart().tableColumn(column);
    }

    /** {@inheritDoc} */
    @Override
    public boolean isNull(int row, int column) {
        if (parts == null) {
            return firstPart().isNull(row, column);
        }
        int part = partForRow(row, column);
        return parts[part].isNull(localRow(row, part), column);
    }

    /** {@inheritDoc} */
    @Override
    public String string(int row, int column) {
        if (parts == null) {
            return firstPart().string(row, column);
        }
        int part = partForRow(row, column);
        return parts[part].string(localRow(row, part), column);
    }

    /** {@inheritDoc} */
    @Override
    public byte[] bytes(int row, int column) {
        if (parts == null) {
            return firstPart().bytes(row, column);
        }
        int part = partForRow(row, column);
        return parts[part].bytes(localRow(row, part), column);
    }

    private PqResult firstPart() {
        if (first == null) {
            throw new IndexOutOfBoundsException();
        }
        return first;
    }

    private int partForRow(int row, int column) {
        int low = 0;
        int high = parts.length;
        Objects.checkIndex(row, rowEnds[high - 1]);
        Objects.checkIndex(column, first.columnCount());
        // Find the first end strictly greater than row; equal ends mark empty parts.
        while (low < high) {
            int mid = (low + high) >>> 1;
            if (rowEnds[mid] <= row) {
                low = mid + 1;
            } else {
                high = mid;
            }
        }
        return low;
    }

    private int localRow(int row, int part) {
        return part == 0 ? row : row - rowEnds[part - 1];
    }
}
