package org.stuntgres.jdbc;

import java.sql.DatabaseMetaData;
import java.sql.SQLException;
import java.util.Properties;

/** Owns the metadata object for this connection. */
abstract class ConnMetaData extends ConnExtensions {
    // Guarded by lock.
    private PgDatabaseMetaData metadata;

    ConnMetaData(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public DatabaseMetaData getMetaData() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (metadata == null) {
                metadata = new PgDatabaseMetaData((PgConnection) this);
            }
            return metadata;
        } finally {
            lock.unlock();
        }
    }
}
