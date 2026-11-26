package org.stuntgres.jdbc;

import java.io.ByteArrayInputStream;
import java.io.InputStream;
import java.io.Reader;
import java.sql.SQLException;
import java.sql.Types;
import java.util.Arrays;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TextGetters;

/** Text, byte and stream views of a result cell. */
abstract class RsTextGetters extends RsColumns {
    RsTextGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public String getString(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null : trim(columnIndex, value);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public String getString(String columnLabel) throws SQLException {
        return getString(findColumn(columnLabel));
    }

    @Override
    public byte[] getBytes(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null
                    : trim(columnIndex, TextGetters.getBytes(value, oid(columnIndex)));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public byte[] getBytes(String columnLabel) throws SQLException {
        return getBytes(findColumn(columnLabel));
    }

    @Override
    public InputStream getAsciiStream(int columnIndex) throws SQLException {
        String value = getString(columnIndex);
        return value == null ? null : TextGetters.getAsciiStream(value);
    }

    @Override
    public InputStream getAsciiStream(String columnLabel) throws SQLException {
        return getAsciiStream(findColumn(columnLabel));
    }

    @Override
    @Deprecated
    public InputStream getUnicodeStream(int columnIndex) throws SQLException {
        String value = getString(columnIndex);
        return value == null ? null : TextGetters.getUnicodeStream(value);
    }

    @Override
    @Deprecated
    public InputStream getUnicodeStream(String columnLabel) throws SQLException {
        return getUnicodeStream(findColumn(columnLabel));
    }

    @Override
    public InputStream getBinaryStream(int columnIndex) throws SQLException {
        byte[] value = getBytes(columnIndex);
        return value == null ? null : new ByteArrayInputStream(value);
    }

    @Override
    public InputStream getBinaryStream(String columnLabel) throws SQLException {
        return getBinaryStream(findColumn(columnLabel));
    }

    @Override
    public Reader getCharacterStream(int columnIndex) throws SQLException {
        String value = getString(columnIndex);
        return value == null ? null : TextGetters.getCharacterStream(value);
    }

    @Override
    public Reader getCharacterStream(String columnLabel) throws SQLException {
        return getCharacterStream(findColumn(columnLabel));
    }

    // The caller holds connection.lock and has read a non-null cell at this index.
    final String trim(int columnIndex, String value) throws SQLException {
        return maxFieldSize > 0 && value.length() > maxFieldSize && trimmable(columnIndex)
                ? value.substring(0, maxFieldSize) : value;
    }

    final byte[] trim(int columnIndex, byte[] value) throws SQLException {
        return maxFieldSize > 0 && value.length > maxFieldSize && trimmable(columnIndex)
                ? Arrays.copyOf(value, maxFieldSize) : value;
    }

    private boolean trimmable(int columnIndex) throws SQLException {
        PgType type = pgType(columnIndex);
        if (type == null) {
            return false;
        }
        return switch (type.sqlType()) {
            case Types.CHAR, Types.VARCHAR, Types.LONGVARCHAR,
                    Types.BINARY, Types.VARBINARY, Types.LONGVARBINARY -> true;
            default -> false;
        };
    }
}
