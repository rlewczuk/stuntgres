package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.io.Reader;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.sql.Clob;
import java.sql.SQLException;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.largeobject.LargeObject;

/**
 * Stuntgres implementation of {@link Clob} over a PostgreSQL large object: the
 * object's bytes are decoded as UTF-8.
 */
public class PgClob extends LobBase implements Clob {
    /**
     * Creates a clob for an existing object without opening it.
     *
     * @param connection the connection the object lives in
     * @param oid the object identifier
     */
    PgClob(BaseConnection connection, long oid) {
        super(connection, oid);
    }

    @Override
    public String getSubString(long pos, int length) throws SQLException {
        assertPosition(pos, length);
        LargeObject object = lo(false);
        object.seek64(pos - 1, LargeObject.SEEK_SET);
        return new String(object.read(length), StandardCharsets.UTF_8);
    }

    @Override
    public Reader getCharacterStream() throws SQLException {
        return new InputStreamReader(getBinaryStream(), StandardCharsets.UTF_8);
    }

    @Override
    public InputStream getAsciiStream() throws SQLException {
        return getBinaryStream();
    }

    @Override
    public Reader getCharacterStream(long pos, long length) throws SQLException {
        checkFreed();
        throw Errors.notImplemented(PgClob.class, "getCharacterStream(long, long)");
    }

    @Override
    public int setString(long pos, String str) throws SQLException {
        checkFreed();
        throw Errors.notImplemented(PgClob.class, "setString(long, String)");
    }

    @Override
    public int setString(long pos, String str, int offset, int len) throws SQLException {
        checkFreed();
        throw Errors.notImplemented(PgClob.class, "setString(long, String, int, int)");
    }

    @Override
    public OutputStream setAsciiStream(long pos) throws SQLException {
        checkFreed();
        throw Errors.notImplemented(PgClob.class, "setAsciiStream(long)");
    }

    @Override
    public Writer setCharacterStream(long pos) throws SQLException {
        checkFreed();
        throw Errors.notImplemented(PgClob.class, "setCharacterStream(long)");
    }

    @Override
    public long position(String pattern, long start) throws SQLException {
        checkFreed();
        throw Errors.notImplemented(PgClob.class, "position(String, long)");
    }

    @Override
    public long position(Clob pattern, long start) throws SQLException {
        checkFreed();
        throw Errors.notImplemented(PgClob.class, "position(Clob, long)");
    }
}