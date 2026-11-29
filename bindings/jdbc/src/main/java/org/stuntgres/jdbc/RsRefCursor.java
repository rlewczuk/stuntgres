package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import org.stuntgres.PGRefCursorResultSet;
import org.stuntgres.core.PgType;
import org.stuntgres.pq.PqResult;

/** The ref-cursor view of a result cell, following design section 3.4. */
abstract class RsRefCursor extends RsXml implements PGRefCursorResultSet {
    // Set only on the result set a FETCH created; guarded by connection.lock.
    String refCursorName;

    RsRefCursor(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    // The caller holds connection.lock.
    @Override
    Object featureObject(int columnIndex, PgType type) throws SQLException {
        if (type.sqlType() != Types.REF_CURSOR) {
            return super.featureObject(columnIndex, type);
        }
        String name = text(columnIndex);
        if (name == null) {
            return null;
        }
        String quoted = connection.escapeIdentifier(name);
        PqResult fetched = connection.execOwn("FETCH ALL IN " + quoted);
        PgResultSet rows = new PgResultSet(null, connection, new PqResultData(fetched),
                ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_READ_ONLY,
                connection.getHoldability(), 0, 0);
        rows.refCursorName = name;
        connection.execOwn("CLOSE " + quoted);
        return rows;
    }

    /**
     * Returns the name of the cursor this result set was fetched from.
     *
     * @return the cursor name, or null when this result set was not fetched from a cursor
     * @deprecated read the {@code refcursor} column with getString instead
     */
    @Override
    @Deprecated
    public String getRefCursor() {
        connection.lock.lock();
        try {
            return refCursorName;
        } finally {
            connection.lock.unlock();
        }
    }
}