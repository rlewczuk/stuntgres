package org.stuntgres.jdbc;

import java.io.InputStream;
import java.sql.Blob;
import java.sql.SQLException;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.largeobject.LargeObject;

/** Stuntgres implementation of {@link Blob} over a PostgreSQL large object. */
public class PgBlob extends LobBase implements Blob {
    /**
     * Creates a blob for an existing object without opening it.
     *
     * @param connection the connection the object lives in
     * @param oid the object identifier
     */
    PgBlob(BaseConnection connection, long oid) {
        super(connection, oid);
    }

    @Override
    public InputStream getBinaryStream(long pos, long length) throws SQLException {
        checkFreed();
        LargeObject sub = lo(false).copy();
        addSubLO(sub);
        sub.seek64(pos - 1, LargeObject.SEEK_SET);
        return sub.getInputStream(length);
    }

    @Override
    public int setBytes(long pos, byte[] bytes) throws SQLException {
        return setBytes(pos, bytes, 0, bytes.length);
    }

    @Override
    public int setBytes(long pos, byte[] bytes, int offset, int len) throws SQLException {
        assertPosition(pos);
        LargeObject object = lo(true);
        object.seek64(pos - 1, LargeObject.SEEK_SET);
        object.write(bytes, offset, len);
        return len;
    }
}