package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.core.CallEscape;

/** Owned by CALL-04-OBJECT-GETTERS. */
abstract class CallObjectGetters extends CallBasicGetters {
    CallObjectGetters(PgConnection connection, CallEscape call, int type, int concurrency,
            int holdability) throws SQLException {
        super(connection, call, type, concurrency, holdability);
    }
}
