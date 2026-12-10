package org.stuntgres.ds.common;

import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import java.util.Properties;
import org.stuntgres.core.DriverUrl;

final class DsUrlSupport {
    static final String DEFAULT_SERVER = "localhost";
    static final String INVALID_URL = "Invalid JDBC URL";

    private DsUrlSupport() {
    }

    static String buildUrl(String[] serverNames, int[] portNumbers, String databaseName,
            Properties properties) {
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

    static String serverNameOrDefault(String name) {
        return name == null || name.isEmpty() ? DEFAULT_SERVER : name;
    }

    static String[] normalizeServerNames(String[] ownedNames) {
        if (ownedNames == null || ownedNames.length == 0) {
            return new String[] {DEFAULT_SERVER};
        }
        for (int i = 0; i < ownedNames.length; i++) {
            ownedNames[i] = serverNameOrDefault(ownedNames[i]);
        }
        return ownedNames;
    }

    static String joinedPorts(int[] portNumbers) {
        StringBuilder list = new StringBuilder();
        for (int i = 0; i < portNumbers.length; i++) {
            if (i != 0) {
                list.append(',');
            }
            list.append(portNumbers[i]);
        }
        return list.toString();
    }

    static int[] parsePorts(String value, boolean lenient) {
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
}
