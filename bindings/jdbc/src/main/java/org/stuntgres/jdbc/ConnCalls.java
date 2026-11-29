package org.stuntgres.jdbc;

import static java.sql.ResultSet.CLOSE_CURSORS_AT_COMMIT;
import static java.sql.ResultSet.CONCUR_READ_ONLY;
import static java.sql.ResultSet.CONCUR_UPDATABLE;
import static java.sql.ResultSet.HOLD_CURSORS_OVER_COMMIT;
import static java.sql.ResultSet.TYPE_FORWARD_ONLY;
import static java.sql.ResultSet.TYPE_SCROLL_INSENSITIVE;
import static java.sql.ResultSet.TYPE_SCROLL_SENSITIVE;

import java.sql.CallableStatement;
import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.PGProperty;
import org.stuntgres.core.CallEscape;

/** Creates callable statements without executing SQL (JDBC-FEATURES 3.1). */
abstract class ConnCalls extends ConnVersionCheck {
    ConnCalls(Properties info, String url) throws SQLException {
        super(info, url);
    }

    @Override
    public CallableStatement prepareCall(String sql) throws SQLException {
        return prepareCall(sql, TYPE_FORWARD_ONLY, CONCUR_READ_ONLY);
    }

    @Override
    public CallableStatement prepareCall(String sql, int type, int concurrency)
            throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return newCall(sql, type, concurrency, getHoldability());
        } finally {
            lock.unlock();
        }
    }

    @Override
    public CallableStatement prepareCall(String sql, int type, int concurrency,
            int holdability) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            return newCall(sql, type, concurrency, holdability);
        } finally {
            lock.unlock();
        }
    }

    // The caller holds the connection lock and has checked that it is open.
    private CallableStatement newCall(String sql, int type, int concurrency, int holdability)
            throws SQLException {
        validateOptions(type, concurrency, holdability);
        CallEscape call = CallEscape.parse(sql, standardConformingStrings(), callMode());
        return new PgCallableStatement((PgConnection) this, call, type, concurrency, holdability);
    }

    private CallEscape.Mode callMode() {
        return switch (EscapeSyntaxCallMode.of(
                PGProperty.ESCAPE_SYNTAX_CALL_MODE.getOrDefault(info))) {
            case SELECT -> CallEscape.Mode.SELECT;
            case CALL_IF_NO_RETURN -> CallEscape.Mode.CALL_IF_NO_RETURN;
            case CALL -> CallEscape.Mode.CALL;
        };
    }

    // ConnFactories.validateOptions is private static (JDBC-CORE 5.5) and out of scope.
    private static void validateOptions(int type, int concurrency, int holdability)
            throws SQLException {
        if (type != TYPE_FORWARD_ONLY && type != TYPE_SCROLL_INSENSITIVE
                && type != TYPE_SCROLL_SENSITIVE) {
            throw Errors.invalidValue("type", type);
        }
        if (concurrency != CONCUR_READ_ONLY && concurrency != CONCUR_UPDATABLE) {
            throw Errors.invalidValue("concurrency", concurrency);
        }
        if (holdability != CLOSE_CURSORS_AT_COMMIT && holdability != HOLD_CURSORS_OVER_COMMIT) {
            throw Errors.invalidValue("holdability", holdability);
        }
    }
}