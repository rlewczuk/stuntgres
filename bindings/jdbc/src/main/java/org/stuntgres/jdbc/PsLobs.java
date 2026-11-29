package org.stuntgres.jdbc;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.OutputStreamWriter;
import java.io.Reader;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.SQLException;
import java.sql.Types;
import org.stuntgres.core.BasicSetters;
import org.stuntgres.largeobject.LargeObject;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Blob and Clob parameters over large objects (design 5.5). */
abstract class PsLobs extends PsMetaData {
    private static final int COPY_CHUNK = 8192;

    PsLobs(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, sql, type, concurrency, holdability, returningColumns);
    }

    @Override
    public void setBlob(int parameterIndex, Blob x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.BLOB, context()));
                return;
            }
            long length = x.length();
            if (length < 0) {
                length = Long.MAX_VALUE;
            }
            try (InputStream in = x.getBinaryStream()) {
                bind(parameterIndex, BasicSetters.setLong(createBlob(in, length)));
            } catch (IOException failure) {
                throw new PSQLException("Unexpected error writing large object to database.",
                        PSQLState.UNEXPECTED_ERROR, failure);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setBlob(int parameterIndex, InputStream x, long length) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.BLOB, context()));
                return;
            }
            if (length < 0) {
                throw new PSQLException("Invalid stream length " + length + ".",
                        PSQLState.INVALID_PARAMETER_VALUE);
            }
            bind(parameterIndex, BasicSetters.setLong(createBlob(x, length)));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setBlob(int parameterIndex, InputStream x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.BLOB, context()));
                return;
            }
            bind(parameterIndex, BasicSetters.setLong(createBlob(x, Long.MAX_VALUE)));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setClob(int parameterIndex, Clob x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.CLOB, context()));
                return;
            }
            bind(parameterIndex, BasicSetters.setLong(createClob(x.getCharacterStream())));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setObject(int parameterIndex, Object x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x instanceof Blob) {
                setBlob(parameterIndex, (Blob) x);
            } else if (x instanceof Clob) {
                setClob(parameterIndex, (Clob) x);
            } else {
                super.setObject(parameterIndex, x);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType) throws SQLException {
        setObject(parameterIndex, x, targetSqlType, -1);
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType, int scale)
            throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x instanceof Blob) {
                setBlob(parameterIndex, (Blob) x);
            } else if (x instanceof Clob) {
                setClob(parameterIndex, (Clob) x);
            } else if (x instanceof InputStream && targetSqlType == Types.BLOB) {
                setBlob(parameterIndex, (InputStream) x);
            } else {
                super.setObject(parameterIndex, x, targetSqlType, scale);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    private long createBlob(InputStream in, long length) throws SQLException {
        LargeObjectManager manager = connection.getLargeObjectAPI();
        long oid = manager.createLO();
        try (LargeObject object = manager.open(oid);
                OutputStream out = object.getOutputStream()) {
            byte[] buffer = new byte[(int) Math.min(length, COPY_CHUNK)];
            while (length > 0) {
                int count = in.read(buffer, 0, (int) Math.min(buffer.length, length));
                if (count < 0) {
                    break;
                }
                out.write(buffer, 0, count);
                length -= count;
            }
        } catch (IOException failure) {
            throw new PSQLException("Unexpected error writing large object to database.",
                    PSQLState.UNEXPECTED_ERROR, failure);
        }
        return oid;
    }

    private long createClob(Reader reader) throws SQLException {
        LargeObjectManager manager = connection.getLargeObjectAPI();
        long oid = manager.createLO();
        try (LargeObject object = manager.open(oid);
                Writer out = new OutputStreamWriter(object.getOutputStream(),
                        StandardCharsets.UTF_8)) {
            reader.transferTo(out);
        } catch (IOException failure) {
            throw new PSQLException("Unexpected error writing large object to database.",
                    PSQLState.UNEXPECTED_ERROR, failure);
        }
        return oid;
    }
}