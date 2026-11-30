package org.stuntgres.jdbc;

import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import java.util.Properties;
import java.util.TimeZone;
import org.stuntgres.PGProperty;
import org.stuntgres.core.ConversionContext;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.core.TypeLookup;
import org.stuntgres.pq.ExecStatus;
import org.stuntgres.pq.PqConnection;
import org.stuntgres.pq.PqException;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Runs driver-owned SQL and maintains session settings used by statement execution.
 * Callers hold the connection lock except for {@link #queryOwn}, which acquires it if needed.
 */
abstract class ConnOwnSql extends ConnCore {
    private static final byte[][] NO_PARAMETERS = new byte[0][];

    private final TypeLookup types;
    private boolean standardConformingStrings;

    ConnOwnSql(Properties info, String url) throws SQLException {
        super(info, url);
        try {
            lock.lock();
            try {
                types = new CatalogTypeLookup(this);
                checkSession();
            } finally {
                lock.unlock();
            }
        } catch (Throwable failure) {
            closeAfterFailure(failure);
            throw failure;
        }
    }

    final PqResult execOwn(String sql) throws SQLException {
        return executeOwn(sql, null);
    }

    final PqResult queryOwn(String sql, String... parameters) throws SQLException {
        byte[][] values = parameters.length == 0 ? NO_PARAMETERS : new byte[parameters.length][];
        for (int i = 0; i < parameters.length; i++) {
            String value = parameters[i];
            if (value != null) {
                values[i] = value.getBytes(StandardCharsets.UTF_8);
            }
        }
        if (lock.isHeldByCurrentThread()) {
            return executeOwn(sql, values);
        }
        lock.lock();
        try {
            return executeOwn(sql, values);
        } finally {
            lock.unlock();
        }
    }

    private PqResult executeOwn(String sql, byte[][] values) throws SQLException {
        PqResult result;
        try {
            PqConnection current = pq();
            result = values == null
                    ? current.exec(sql)
                    : current.execParams(sql, null, values, null);
        } catch (PqException e) {
            throw ownFailure(e);
        }
        return ownResult(result);
    }

    private SQLException ownFailure(PqException executionFailure) {
        // Drain while still attached, before mapping can retire a BAD session.
        Throwable drainFailure = null;
        try {
            drainNotices(this::addWarning);
        } catch (Throwable secondary) {
            drainFailure = secondary;
        }
        SQLException primary = failure(executionFailure);
        if (drainFailure != null) {
            suppress(primary, drainFailure);
        }
        return primary;
    }

    private PqResult ownResult(PqResult result) throws SQLException {
        int status = result.status();
        if (status == ExecStatus.COMMAND_OK) {
            clearTransactionFailureIfRecovered();
        }
        drainNotices(this::addWarning);
        return switch (status) {
            case ExecStatus.FATAL_ERROR, ExecStatus.NONFATAL_ERROR, ExecStatus.BAD_RESPONSE ->
                throw serverError(result);
            default -> result;
        };
    }

    final boolean standardConformingStrings() {
        return standardConformingStrings;
    }

    final ConversionContext conversionContext() {
        return new ConversionContext(TimeZone.getDefault(), typeLookup(),
                "unspecified".equals(PGProperty.STRING_TYPE.getOrNull(info)),
                PGProperty.CONVERT_BOOLEAN_TO_NUMERIC.getBoolean(info));
    }

    final TypeLookup typeLookup() {
        return types;
    }

    final void checkSession() throws SQLException {
        String encoding;
        String dateStyle;
        try {
            PqConnection current = pq();
            encoding = current.parameterStatus("client_encoding");
            dateStyle = current.parameterStatus("DateStyle");
            standardConformingStrings =
                    "on".equals(current.parameterStatus("standard_conforming_strings"));
        } catch (PqException e) {
            throw failure(e);
        }
        if ((!"UTF8".equals(encoding) && !PGProperty.ALLOW_ENCODING_CHANGES.getBoolean(info))
                || dateStyle == null || !dateStyle.startsWith("ISO")) {
            PSQLException failure = new PSQLException(
                    "The session changed client_encoding or DateStyle; the connection was closed.",
                    PSQLState.CONNECTION_FAILURE);
            closeAfterFailure(failure);
            throw failure;
        }
    }

    private void closeAfterFailure(Throwable primary) {
        try {
            super.close();
        } catch (Throwable cleanup) {
            suppress(primary, cleanup);
        }
    }

    private static void suppress(Throwable primary, Throwable secondary) {
        if (primary != secondary) {
            try {
                primary.addSuppressed(secondary);
            } catch (Throwable ignored) {
                // Recording a secondary failure must not replace the primary.
            }
        }
    }

    String beginSql() {
        return "BEGIN";
    }

    int beginExecute(NativeStatement first, boolean atomic) throws SQLException {
        return 0;
    }

    void endExecute(int token, boolean failed) throws SQLException {
        checkSession();
    }
}
