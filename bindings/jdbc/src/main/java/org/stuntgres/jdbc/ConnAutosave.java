package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.util.Properties;

/** Owned by CONN-04B-AUTOSAVE. */
abstract class ConnAutosave extends ConnSavepoints {
    ConnAutosave(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
