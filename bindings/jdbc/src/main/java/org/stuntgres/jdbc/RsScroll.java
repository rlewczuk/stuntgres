package org.stuntgres.jdbc;

import java.sql.SQLException;

/** Scroll movement and fetch hints for the shared result cursor. */
abstract class RsScroll extends RsCore {
    RsScroll(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public boolean previous() throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            return moveTo(row - 1);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean first() throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            if (rowCount == 0) {
                return false;
            }
            row = 0;
            return true;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean last() throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            if (rowCount == 0) {
                return false;
            }
            row = rowCount - 1;
            return true;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void beforeFirst() throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            row = -1;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void afterLast() throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            row = rowCount;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean absolute(int index) throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            return moveTo(index < 0 ? rowCount + index : index - 1);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean relative(int offset) throws SQLException {
        connection.lock.lock();
        try {
            checkScrollable();
            return moveTo((long) row + offset);
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock. Only actual row positions return true.
    private boolean moveTo(long position) {
        row = (int) Math.min(rowCount, Math.max(-1, position));
        return row >= 0 && row < rowCount;
    }

    @Override
    public void setFetchDirection(int direction) throws SQLException {
        connection.lock.lock();
        try {
            switch (direction) {
                case FETCH_FORWARD -> checkOpen();
                case FETCH_REVERSE, FETCH_UNKNOWN -> checkScrollable();
                default -> {
                    checkOpen();
                    throw Errors.invalidValue("fetchDirection", direction);
                }
            }
            fetchDirection = direction;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getFetchDirection() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return fetchDirection;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setFetchSize(int size) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (size < 0) {
                throw Errors.invalidValue("fetchSize", size);
            }
            fetchSize = size;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getFetchSize() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            return fetchSize;
        } finally {
            connection.lock.unlock();
        }
    }
}
