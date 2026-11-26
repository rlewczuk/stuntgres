package org.stuntgres.ds.common;

import java.io.PrintWriter;
import java.io.Serializable;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.SQLException;
import java.util.Map;
import java.util.Properties;
import java.util.logging.Logger;
import javax.sql.CommonDataSource;
import org.stuntgres.PGProperty;
import org.stuntgres.core.DriverUrl;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

abstract class DsStore implements CommonDataSource, Serializable {
    private static final long serialVersionUID = 1L;
    private static final String DEFAULT_SERVER = "localhost";
    private static final String INVALID_URL = "Invalid JDBC URL";

    private String[] serverNames = {DEFAULT_SERVER};
    private int[] portNumbers = {0};
    private String databaseName = "";
    private String user;
    private String password;
    private Properties properties = new Properties();

    /** Returns the first configured server name. */
    public String getServerName() {
        return serverNames[0];
    }

    /** Returns the stored server-name array. */
    public String[] getServerNames() {
        return serverNames;
    }

    /** Sets one server name; a null or empty name selects localhost. */
    public void setServerName(String name) {
        serverNames = new String[] {serverNameOrDefault(name)};
    }

    /** Copies the server names, defaulting absent names to localhost. */
    public void setServerNames(String[] names) {
        serverNames = normalizeServerNames(
            names == null || names.length == 0 ? null : names.clone());
    }

    /** Returns the first configured port, where zero means the default port. */
    public int getPortNumber() {
        return portNumbers[0];
    }

    /** Returns the stored port array. */
    public int[] getPortNumbers() {
        return portNumbers;
    }

    /** Sets one port, where zero means the default port. */
    public void setPortNumber(int port) {
        portNumbers = new int[] {port};
    }

    /** Copies the ports; a null or empty array sets one default port. */
    public void setPortNumbers(int[] ports) {
        portNumbers = ports == null || ports.length == 0 ? new int[] {0} : ports.clone();
    }

    /** Returns the configured database name. */
    public String getDatabaseName() {
        return databaseName;
    }

    /** Sets the database name for future connections. */
    public void setDatabaseName(String name) {
        databaseName = name;
    }

    /** Returns the configured connection user. */
    public String getUser() {
        return user;
    }

    /** Sets the user used by {@link #getConnection()}. */
    public void setUser(String user) {
        this.user = user;
    }

    /** Returns the configured connection password. */
    public String getPassword() {
        return password;
    }

    /** Sets the password used by {@link #getConnection()}. */
    public void setPassword(String password) {
        this.password = password;
    }

    /** Builds a JDBC URL without the bean's connection credentials. */
    public String getUrl() {
        if (serverNames.length != portNumbers.length) {
            throw new IllegalArgumentException("Server and port counts must match");
        }
        for (int i = 0; i < serverNames.length; i++) {
            // DriverUrl discards an empty final entry if no port keeps it in the list.
            boolean allowEmpty = i == 0 || i < serverNames.length - 1 || portNumbers[i] != 0;
            if (!isHostToken(serverNames[i], allowEmpty)) {
                throw new IllegalArgumentException("Invalid DataSource host");
            }
        }
        StringBuilder url = new StringBuilder(DriverUrl.PREFIX).append("//");
        for (int i = 0; i < serverNames.length; i++) {
            if (i != 0) {
                url.append(',');
            }
            url.append(serverNames[i]);
            int port = portNumbers[i];
            if (port != 0) {
                url.append(':').append(port);
            }
        }
        url.append('/');
        if (databaseName != null && !databaseName.isEmpty()) {
            url.append(URLEncoder.encode(databaseName, StandardCharsets.UTF_8));
        }
        if (!properties.isEmpty()) {
            char separator = '?';
            for (Map.Entry<Object, Object> entry : properties.entrySet()) {
                url.append(separator)
                    .append(URLEncoder.encode((String) entry.getKey(), StandardCharsets.UTF_8))
                    .append('=')
                    .append(URLEncoder.encode((String) entry.getValue(), StandardCharsets.UTF_8));
                separator = '&';
            }
        }
        return url.toString();
    }

    /** Alias for {@link #getUrl()}. */
    public String getURL() {
        return getUrl();
    }

    /** Replaces the bean's state with the configuration parsed from a JDBC URL. */
    public void setUrl(String url) {
        Properties parsed = DriverUrl.parse(url, null);
        if (parsed == null) {
            throw new IllegalArgumentException(INVALID_URL);
        }
        String[] names = remove(parsed, PGProperty.PG_HOST).split(",");
        int[] ports = parsePorts(remove(parsed, PGProperty.PG_PORT), false);
        String database = remove(parsed, PGProperty.PG_DBNAME);
        String parsedUser = remove(parsed, PGProperty.USER);
        String parsedPassword = remove(parsed, PGProperty.PASSWORD);

        serverNames = names;
        portNumbers = ports;
        databaseName = database;
        user = parsedUser;
        password = parsedPassword;
        properties = parsed;
    }

    /** Alias for {@link #setUrl(String)}. */
    public void setURL(String url) {
        setUrl(url);
    }

    /** Returns the value of a named connection property. */
    public String getProperty(String name) throws SQLException {
        return getProperty(namedProperty(name));
    }

    /** Sets the value of a named connection property. */
    public void setProperty(String name, String value) throws SQLException {
        setProperty(namedProperty(name), value);
    }

    /** Returns the stored value, or the enum default for an absent generic property. */
    public String getProperty(PGProperty property) {
        return switch (property) {
            case PG_HOST -> String.join(",", serverNames);
            case PG_PORT -> joinedPorts();
            case PG_DBNAME -> databaseName;
            case USER -> user;
            case PASSWORD -> password;
            default -> property.getOrDefault(properties);
        };
    }

    final boolean getBooleanProperty(PGProperty property) {
        return property.getBoolean(properties);
    }

    final int getIntProperty(PGProperty property) {
        return property.getIntNoCheck(properties);
    }

    final int getExplicitProtocolVersionProperty() {
        PGProperty property = PGProperty.PROTOCOL_VERSION;
        return property.isPresent(properties) ? getIntProperty(property) : 0;
    }

    final boolean hasLoadBalanceHostsProperty() {
        return PGProperty.LOAD_BALANCE_HOSTS.isPresent(properties);
    }

    /** Sets a connection property; null clears the value or resets the host or port list. */
    public void setProperty(PGProperty property, String value) {
        switch (property) {
            case PG_HOST -> serverNames =
                normalizeServerNames(value == null ? null : value.split(","));
            case PG_PORT -> portNumbers = parsePorts(value, true);
            case PG_DBNAME -> databaseName = value;
            case USER -> user = value;
            case PASSWORD -> password = value;
            default -> property.set(properties, value);
        }
    }

    /** Returns the description of this data source. */
    public abstract String getDescription();

    /** Opens a connection using the configured bean credentials. */
    public Connection getConnection() throws SQLException {
        return getConnection(user, password);
    }

    /** Opens a connection using only the supplied credentials, without modifying the bean. */
    public Connection getConnection(String user, String password) throws SQLException {
        String url = getUrl();
        Properties credentials = new Properties();
        if (user != null) {
            PGProperty.USER.set(credentials, user);
        }
        if (password != null) {
            PGProperty.PASSWORD.set(credentials, password);
        }
        return DriverManager.getConnection(url, credentials);
    }

    @Override
    public PrintWriter getLogWriter() {
        return null;
    }

    @Override
    public void setLogWriter(PrintWriter writer) {
        // No per-data-source log writer.
    }

    @Override
    public Logger getParentLogger() {
        return Logger.getLogger("org.stuntgres");
    }

    @Override
    public int getLoginTimeout() {
        return PGProperty.LOGIN_TIMEOUT.getIntNoCheck(properties);
    }

    @Override
    public void setLoginTimeout(int seconds) {
        PGProperty.LOGIN_TIMEOUT.set(properties, seconds);
    }

    private static boolean isHostToken(String host, boolean allowEmpty) {
        if (host == null || host.isEmpty()) {
            return host != null && allowEmpty;
        }
        int end = host.length();
        if (host.charAt(0) != '[') {
            return isHostText(host, 0, end, false);
        }
        if (host.charAt(--end) != ']') {
            return false;
        }
        int zone = host.indexOf('%', 1);
        return zone < 0 ? isIpv6Address(host, end)
            : end - zone > 3 && host.startsWith("%25", zone)
                && isIpv6Address(host, zone) && isHostText(host, zone + 3, end, true);
    }

    private static boolean isHostText(String host, int start, int end, boolean zone) {
        for (int i = start; i < end;) {
            int c = host.codePointAt(i);
            if (c == '%') {
                if (end - i < 3 || !isAsciiHex(host.charAt(i + 1))
                    || !isAsciiHex(host.charAt(i + 2))) {
                    return false;
                }
                i += 3;
            } else if (isHostCharacter(c, zone)) {
                i += Character.charCount(c);
            } else {
                return false;
            }
        }
        return true;
    }

    private static boolean isHostCharacter(int c, boolean zone) {
        if (c < 0x80) {
            return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || isAsciiDigit(c)
                || c == '-' || c == '.' || c == '_' || c == '~'
                || (!zone && "!$&'()*+;=".indexOf(c) >= 0);
        }
        return !zone && !(c >= Character.MIN_SURROGATE && c <= Character.MAX_SURROGATE)
            && !Character.isWhitespace(c) && !Character.isSpaceChar(c)
            && !Character.isISOControl(c);
    }

    private static boolean isIpv6Address(String host, int end) {
        boolean compressed = end >= 3 && host.charAt(1) == ':' && host.charAt(2) == ':';
        int groups = 0;
        int i = compressed ? 3 : 1;
        while (i < end) {
            int start = i;
            while (i < end && i - start < 4 && isAsciiHex(host.charAt(i))) {
                i++;
            }
            if (i == start || groups == 8) {
                return false;
            }
            if (i < end && host.charAt(i) == '.') {
                return (compressed ? groups + 2 < 8 : groups + 2 == 8)
                    && isIpv4Tail(host, start, end);
            }
            groups++;
            if (i < end && (host.charAt(i++) != ':' || i == end)) {
                return false;
            }
            if (i < end && host.charAt(i) == ':') {
                if (compressed) {
                    return false;
                }
                compressed = true;
                i++;
            }
        }
        return compressed ? groups < 8 : groups == 8;
    }

    private static boolean isIpv4Tail(String host, int i, int end) {
        for (int octets = 1; i < end; octets++) {
            int start = i;
            int value = 0;
            while (i < end && i - start < 3 && isAsciiDigit(host.charAt(i))) {
                value = value * 10 + host.charAt(i++) - '0';
            }
            if (i == start || value > 255 || (i - start > 1 && host.charAt(start) == '0')) {
                return false;
            }
            if (i == end || octets == 4) {
                return i == end && octets == 4;
            }
            if (host.charAt(i++) != '.') {
                return false;
            }
        }
        return false;
    }

    private static boolean isAsciiHex(int c) {
        return isAsciiDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F';
    }

    private static boolean isAsciiDigit(int c) {
        return c >= '0' && c <= '9';
    }

    private static PGProperty namedProperty(String name) throws PSQLException {
        PGProperty property = PGProperty.forName(name);
        if (property == null) {
            throw new PSQLException("Unsupported property name: " + name,
                PSQLState.INVALID_PARAMETER_VALUE);
        }
        return property;
    }

    private static String remove(Properties parsed, PGProperty property) {
        return (String) parsed.remove(property.getName());
    }

    private static String serverNameOrDefault(String name) {
        return name == null || name.isEmpty() ? DEFAULT_SERVER : name;
    }

    private static String[] normalizeServerNames(String[] ownedNames) {
        if (ownedNames == null || ownedNames.length == 0) {
            return new String[] {DEFAULT_SERVER};
        }
        for (int i = 0; i < ownedNames.length; i++) {
            ownedNames[i] = serverNameOrDefault(ownedNames[i]);
        }
        return ownedNames;
    }

    private String joinedPorts() {
        StringBuilder list = new StringBuilder();
        for (int i = 0; i < portNumbers.length; i++) {
            if (i != 0) {
                list.append(',');
            }
            list.append(portNumbers[i]);
        }
        return list.toString();
    }

    private static int[] parsePorts(String value, boolean lenient) {
        if (value == null) {
            return new int[] {0};
        }
        // Like DriverUrl, drop trailing empty tokens, not leading or interior ones.
        int limit = value.length();
        while (limit > 0 && value.charAt(limit - 1) == ',') {
            limit--;
        }
        if (limit == 0) {
            return new int[lenient ? 1 : 0];
        }
        int count = 1;
        for (int i = 0; i < limit; i++) {
            if (value.charAt(i) == ',') {
                count++;
            }
        }
        int[] ports = new int[count];
        int start = 0;
        for (int i = 0; i < count; i++) {
            int end = i == count - 1 ? limit : value.indexOf(',', start);
            try {
                ports[i] = Integer.parseInt(value, start, end, 10);
            } catch (NumberFormatException invalidPort) {
                if (!lenient) {
                    throw new IllegalArgumentException(INVALID_URL);
                }
                // Plain bean properties use the default port for an unparsable element.
            }
            start = end + 1;
        }
        return ports;
    }
}
