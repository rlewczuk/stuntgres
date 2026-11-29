package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.largeobject.LargeObjectManager;

/** Creates the large-object API of a connection on its first use. */
abstract class ConnLobs extends ConnCalls {
    private LargeObjectManager largeObjectManager;

    ConnLobs(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public LargeObjectManager getLargeObjectAPI() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (largeObjectManager == null) {
                largeObjectManager = new LargeObjectManager(this);
            }
            return largeObjectManager;
        } finally {
            lock.unlock();
        }
    }
}
