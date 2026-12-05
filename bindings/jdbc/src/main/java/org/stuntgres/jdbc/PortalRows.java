package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Objects;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;

/**
 * A rows view over a server-side portal: the executing statement fetched the first
 * slice, and each later slice is one Execute when the reader reaches the end of the
 * fetched rows.
 */
final class PortalRows implements ResultData, SliceRows {
    private final StmtRun owner;
    private final String statementName;
    private final String portalName;
    private final ArrayList<PqResult> parts = new ArrayList<>();
    // Cumulative row counts of the parts, found by binary search per row.
    private int[] rowEnds = new int[1];
    private int rowCount;
    private boolean complete;
    private boolean closed;
    private boolean released;

    PortalRows(StmtRun owner, String statementName, String portalName, PqResult first) {
        this.owner = owner;
        this.statementName = statementName;
        this.portalName = portalName;
        parts.add(first);
        rowEnds[0] = first.rowCount();
        rowCount = rowEnds[0];
        complete = !first.suspended();
    }

    /** {@inheritDoc} */
    @Override
    public boolean complete() {
        return complete;
    }

    /**
     * Releases the portal and its prepared statement when the first slice ended the
     * query, so a result smaller than the fetch size holds no server cursor.
     *
     * @throws SQLException when releasing the finished portal fails
     */
    void closeIfComplete() throws SQLException {
        if (!complete) {
            return;
        }
        SQLException failure = release();
        if (failure != null) {
            throw failure;
        }
    }

    /** {@inheritDoc} */
    @Override
    public boolean fetchSlice(int size) throws SQLException {
        owner.connection.lock.lock();
        try {
            if (closed || complete) {
                return false;
            }
            int before = rowCount;
            PqResult result;
            try {
                result = fetch(size);
            } catch (SQLException failure) {
                // A failed Execute leaves the portal unusable; release it and stop.
                closed = true;
                complete = true;
                SQLException closeFailure = release();
                if (closeFailure != null) {
                    StmtRun.suppress(failure, closeFailure);
                }
                throw failure;
            }
            append(result);
            if (result.suspended()) {
                return rowCount > before;
            }
            complete = true;
            SQLException closeFailure = release();
            if (closeFailure != null) {
                throw closeFailure;
            }
            return rowCount > before;
        } finally {
            owner.connection.lock.unlock();
        }
    }

    /** {@inheritDoc} */
    @Override
    public void close() throws SQLException {
        if (closed || complete) {
            return;
        }
        closed = true;
        SQLException failure = release();
        if (failure != null) {
            throw failure;
        }
    }

    /** {@inheritDoc} */
    @Override
    public int rowCount() {
        return rowCount;
    }

    /** {@inheritDoc} */
    @Override
    public int columnCount() {
        return first().columnCount();
    }

    /** {@inheritDoc} */
    @Override
    public String name(int column) {
        return first().fieldName(column);
    }

    /** {@inheritDoc} */
    @Override
    public int typeOid(int column) {
        return first().typeOid(column);
    }

    /** {@inheritDoc} */
    @Override
    public int typeModifier(int column) {
        return first().typeModifier(column);
    }

    /** {@inheritDoc} */
    @Override
    public int tableOid(int column) {
        return first().tableOid(column);
    }

    /** {@inheritDoc} */
    @Override
    public int tableColumn(int column) {
        return first().tableColumn(column);
    }

    /** {@inheritDoc} */
    @Override
    public boolean isNull(int row, int column) {
        int part = partForRow(row, column);
        return parts.get(part).isNull(localRow(row, part), column);
    }

    /** {@inheritDoc} */
    @Override
    public String string(int row, int column) {
        int part = partForRow(row, column);
        return parts.get(part).string(localRow(row, part), column);
    }

    /** {@inheritDoc} */
    @Override
    public byte[] bytes(int row, int column) {
        int part = partForRow(row, column);
        return parts.get(part).bytes(localRow(row, part), column);
    }

    private PqResult first() {
        return parts.get(0);
    }

    private void append(PqResult result) {
        int part = parts.size();
        parts.add(result);
        if (part == rowEnds.length) {
            rowEnds = Arrays.copyOf(rowEnds, part + 1);
        }
        rowCount += result.rowCount();
        rowEnds[part] = rowCount;
    }

    private PqResult fetch(int size) throws SQLException {
        owner.executing = true;
        Throwable primary = null;
        try {
            owner.startTimer();
            PqResult result;
            try {
                result = owner.connection.pq().executePortal(portalName, size);
            } catch (PqException failure) {
                throw owner.connection.failureWithNotices(failure, owner);
            }
            try {
                owner.drainNotices();
            } catch (Throwable failure) {
                if (StmtRun.isErrorStatus(result.status())) {
                    SQLException mapped = owner.serverError(result);
                    StmtRun.suppress(mapped, failure);
                    throw mapped;
                }
                throw failure;
            }
            if (StmtRun.isErrorStatus(result.status())) {
                throw owner.serverError(result);
            }
            return result;
        } catch (Throwable failure) {
            primary = failure;
            throw failure;
        } finally {
            finishFetch(primary);
        }
    }

    private void finishFetch(Throwable primary) throws SQLException {
        try {
            owner.stopTimer();
        } catch (Throwable failure) {
            if (primary == null) {
                throw failure;
            }
            StmtRun.suppress(primary, failure);
        } finally {
            owner.executing = false;
        }
    }

    private SQLException release() {
        if (released) {
            return null;
        }
        released = true;
        return owner.closePortal(portalName, statementName);
    }

    private int partForRow(int row, int column) {
        Objects.checkIndex(row, rowCount);
        Objects.checkIndex(column, columnCount());
        int low = 0;
        int high = parts.size();
        // The first cumulative end strictly above the row owns it; equal ends are empty.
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