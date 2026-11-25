package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.Properties;

/** Connection-local settings, owned by CONN-05-SESSION. */
abstract class ConnSettings extends ConnAutosave {
    private int holdability = ResultSet.CLOSE_CURSORS_AT_COMMIT;

    ConnSettings(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public int getHoldability() throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return holdability;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setHoldability(int holdability) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            if (holdability != ResultSet.CLOSE_CURSORS_AT_COMMIT
                    && holdability != ResultSet.HOLD_CURSORS_OVER_COMMIT) {
                throw Errors.invalidValue("holdability", holdability);
            }
            this.holdability = holdability;
        } finally {
            lock.unlock();
        }
    }
}
