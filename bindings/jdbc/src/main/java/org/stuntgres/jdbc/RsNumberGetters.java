package org.stuntgres.jdbc;

import java.math.BigDecimal;
import java.sql.SQLException;
import org.stuntgres.core.DecimalGetters;
import org.stuntgres.core.IntegerGetters;

/** Numeric conversions of the current result row's untrimmed cell text. */
abstract class RsNumberGetters extends RsTextGetters {
    RsNumberGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public boolean getBoolean(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value != null && IntegerGetters.getBoolean(value, oid(columnIndex));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public boolean getBoolean(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getBoolean(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public byte getByte(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? 0 : IntegerGetters.getByte(value, oid(columnIndex), context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public byte getByte(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getByte(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public short getShort(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? 0 : IntegerGetters.getShort(value, oid(columnIndex), context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public short getShort(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getShort(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getInt(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? 0 : IntegerGetters.getInt(value, oid(columnIndex), context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int getInt(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getInt(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public long getLong(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? 0L : IntegerGetters.getLong(value, oid(columnIndex), context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public long getLong(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getLong(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public float getFloat(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? 0.0f
                    : DecimalGetters.getFloat(value, oid(columnIndex), context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public float getFloat(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getFloat(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public double getDouble(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? 0.0d
                    : DecimalGetters.getDouble(value, oid(columnIndex), context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public double getDouble(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getDouble(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public BigDecimal getBigDecimal(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null
                    : DecimalGetters.getBigDecimal(value, oid(columnIndex), context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public BigDecimal getBigDecimal(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getBigDecimal(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Deprecated
    @Override
    public BigDecimal getBigDecimal(int columnIndex, int scale) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null
                    : DecimalGetters.getBigDecimal(value, oid(columnIndex), scale, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Deprecated
    @Override
    public BigDecimal getBigDecimal(String columnLabel, int scale) throws SQLException {
        connection.lock.lock();
        try {
            return getBigDecimal(findColumn(columnLabel), scale);
        } finally {
            connection.lock.unlock();
        }
    }
}
