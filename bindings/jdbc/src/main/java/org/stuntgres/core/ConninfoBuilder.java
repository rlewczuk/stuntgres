package org.stuntgres.core;

import java.sql.SQLException;
import java.util.Properties;
import java.util.TimeZone;
import org.stuntgres.PGProperty;
import org.stuntgres.pq.Conninfo;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Builds the fixed libpq keyword set from effective JDBC properties. */
public final class ConninfoBuilder {
    private ConninfoBuilder() {
    }

    /**
     * Builds connection text without changing the properties or the supplied JVM zone.
     *
     * @throws SQLException when a specified typed property or rejected setting is invalid
     */
    public static String build(Properties info, TimeZone jvmZone) throws SQLException {
        validate(info);
        String host = PGProperty.PG_HOST.getOrDefault(info);
        if (host.isEmpty()) {
            host = "localhost";
        }
        String port = PGProperty.PG_PORT.getOrDefault(info);
        String user = PGProperty.USER.getOrNull(info);
        if (user == null || user.isEmpty()) {
            user = "postgres";
        }
        String database = PGProperty.PG_DBNAME.getOrNull(info);
        if (database == null || database.isEmpty()) {
            database = user;
        }
        String password = PGProperty.PASSWORD.getOrNull(info);
        String application = PGProperty.APPLICATION_NAME.getOrDefault(info);
        String schema = PGProperty.CURRENT_SCHEMA.getOrNull(info);
        String rawOptions = PGProperty.OPTIONS.getOrNull(info);
        String zone = jvmZone.getID();
        if (zone.length() == 9 && zone.startsWith("GMT")
                && (zone.charAt(3) == '+' || zone.charAt(3) == '-') && zone.charAt(6) == ':'
                && digit(zone.charAt(4)) && digit(zone.charAt(5))
                && digit(zone.charAt(7)) && digit(zone.charAt(8))) {
            zone = "GMT" + (zone.charAt(3) == '+' ? '-' : '+') + zone.substring(4);
        }
        StringBuilder options = new StringBuilder("-c DateStyle=ISO -c TimeZone=");
        optionValue(options, zone);
        if (schema != null) {
            options.append(" -c search_path=");
            optionValue(options, schema);
        }
        if (rawOptions != null) {
            options.append(' ').append(rawOptions);
        }
        Conninfo conninfo = new Conninfo().add("host", host).add("port", port)
                .add("user", user).add("dbname", database);
        if (password != null) {
            conninfo.add("password", password);
        }
        return conninfo.add("client_encoding", "UTF8").add("application_name", application)
                .add("sslmode", "disable").add("gssencmode", "disable")
                .add("options", options.toString()).toString();
    }

    private static void validate(Properties info) throws PSQLException {
        PGProperty.DEFAULT_ROW_FETCH_SIZE.getInt(info);
        PGProperty.QUERY_TIMEOUT.getInt(info);
        PGProperty.LOGIN_TIMEOUT.getInt(info);
        PGProperty.GSS_RESPONSE_TIMEOUT.getInt(info);
        PGProperty.SCRAM_MAX_ITERATIONS.getInt(info);
        PGProperty.SSL_RESPONSE_TIMEOUT.getInt(info);
        PGProperty.ADAPTIVE_FETCH_MAXIMUM.getInt(info);
        PGProperty.ADAPTIVE_FETCH_MINIMUM.getInt(info);
        PGProperty.CANCEL_SIGNAL_TIMEOUT.getInt(info);
        PGProperty.CONNECT_TIMEOUT.getInt(info);
        PGProperty.DATABASE_METADATA_CACHE_FIELDS.getInt(info);
        PGProperty.DATABASE_METADATA_CACHE_FIELDS_MIB.getInt(info);
        PGProperty.HOST_RECHECK_SECONDS.getInt(info);
        PGProperty.MAX_SEND_BUFFER_SIZE.getInt(info);
        PGProperty.PREPARED_STATEMENT_CACHE_QUERIES.getInt(info);
        PGProperty.PREPARED_STATEMENT_CACHE_SIZE_MIB.getInt(info);
        PGProperty.PREPARE_THRESHOLD.getInt(info);
        PGProperty.PROTOCOL_VERSION.getInt(info);
        PGProperty.RECEIVE_BUFFER_SIZE.getInt(info);
        PGProperty.REWRITE_BATCHED_INSERTS_SIZE.getInt(info);
        PGProperty.SEND_BUFFER_SIZE.getInt(info);
        PGProperty.SOCKET_TIMEOUT.getInt(info);
        PGProperty.UNKNOWN_LENGTH.getInt(info);
        String stringType = PGProperty.STRING_TYPE.getOrNull(info);
        if (stringType != null && !stringType.equals("unspecified") && !stringType.equals("varchar")) {
            throw new PSQLException("Invalid value for stringtype: " + stringType + ".",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
        String replication = PGProperty.REPLICATION.getOrNull(info);
        if (replication != null && !replication.equals("false")) {
            throw new PSQLException("Invalid value for replication: " + replication + ".",
                    PSQLState.NOT_IMPLEMENTED);
        }
    }

    private static void optionValue(StringBuilder options, String value) {
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (c == ' ' || c == '\\') {
                options.append('\\');
            }
            options.append(c);
        }
    }

    private static boolean digit(char c) {
        return c >= '0' && c <= '9';
    }
}
