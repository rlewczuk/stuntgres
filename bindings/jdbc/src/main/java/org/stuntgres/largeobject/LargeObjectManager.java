package org.stuntgres.largeobject;

import java.sql.SQLException;
import org.stuntgres.core.BaseConnection;

/** Owned by LOB-01B-MANAGER. */
public class LargeObjectManager {
    /**
     * Creates the manager for a connection.
     *
     * @param connection the connection large objects live in
     * @throws SQLException when the connection is closed
     */
    public LargeObjectManager(BaseConnection connection) throws SQLException {
    }
}
