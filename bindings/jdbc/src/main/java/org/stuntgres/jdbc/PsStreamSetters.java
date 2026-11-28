package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.Reader;
import java.sql.SQLException;
import org.stuntgres.core.StreamSetters;

/**
 * The PreparedStatement stream and reader setters, whose conversions are those of
 * StreamSetters (CORE 9.2).
 */
abstract class PsStreamSetters extends PsDateTimeSetters {
    PsStreamSetters(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }

    @Override
    public void setAsciiStream(int parameterIndex, InputStream x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setAsciiStream(x, length, context()));
    }

    @Override
    @Deprecated
    public void setUnicodeStream(int parameterIndex, InputStream x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setUnicodeStream(x, length, context()));
    }

    @Override
    public void setBinaryStream(int parameterIndex, InputStream x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setBinaryStream(x, length < 0 ? -2 : length));
    }

    @Override
    public void setBinaryStream(int parameterIndex, InputStream x, long length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setBinaryStream(x, length < 0 ? -2 : length));
    }

    @Override
    public void setBinaryStream(int parameterIndex, InputStream x) throws SQLException {
        bind(parameterIndex, StreamSetters.setBinaryStream(x, -1));
    }

    @Override
    public void setCharacterStream(int parameterIndex, Reader x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setCharacterStream(x, length, context()));
    }

    @Override
    public void setCharacterStream(int parameterIndex, Reader x) throws SQLException {
        bind(parameterIndex, StreamSetters.setCharacterStream(x, context()));
    }
}
