package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.copy.CopyOut;
import org.stuntgres.pq.PqResult;

/** Copy to the client; owned by COPY-01B-OUT. */
final class CopyOutOp extends CopyOp implements CopyOut {
    CopyOutOp(ConnCopyState connection, PqResult start, int token) throws SQLException {
        super(connection, start, token);
        throw Errors.notImplemented(CopyOut.class, "readFromCopy()");
    }

    @Override
    public byte[] readFromCopy() throws SQLException {
        throw Errors.notImplemented(CopyOut.class, "readFromCopy()");
    }

    @Override
    public byte[] readFromCopy(boolean block) throws SQLException {
        throw Errors.notImplemented(CopyOut.class, "readFromCopy()");
    }

    @Override
    public void cancelCopy() throws SQLException {
        throw Errors.notImplemented(CopyOut.class, "readFromCopy()");
    }
}