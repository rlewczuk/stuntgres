package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.core.CallEscape;

/** Owned by CALL-03-BASIC-GETTERS. */
abstract class CallBasicGetters extends CallCore {
    CallBasicGetters(PgConnection connection, CallEscape call, int type, int concurrency,
            int holdability) throws SQLException {
        super(connection, call, type, concurrency, holdability);
    }
}
