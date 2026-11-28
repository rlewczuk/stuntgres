package org.stuntgres.copy;

import java.sql.SQLException;
import org.stuntgres.core.BaseConnection;

/** Owned by COPY-02-MANAGER. */
public class CopyManager {
    /**
     * Creates the manager for a connection.
     *
     * @param connection the connection COPY operations run on
     * @throws SQLException when the connection is closed
     */
    public CopyManager(BaseConnection connection) throws SQLException {
    }
}
