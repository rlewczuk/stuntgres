package org.stuntgres.core;

import java.net.URLDecoder;
import java.nio.charset.StandardCharsets;
import java.util.Properties;

/** Parses stuntgres JDBC URLs without resolving hosts or consulting external configuration. */
public final class DriverUrl {
    /** The canonical, case-sensitive URL prefix. */
    public static final String PREFIX = "jdbc:stuntgres:";

    private static final String POSTGRESQL_PREFIX = "jdbc:postgresql:";

    private DriverUrl() {
    }

    /** Returns whether the URL starts with a currently owned prefix, regardless of grammar. */
    public static boolean hasPrefix(String url) {
        return prefixLength(url) != 0;
    }

    private static int prefixLength(String url) {
        if (url.startsWith(PREFIX)) {
            return PREFIX.length();
        }
        return url.startsWith(POSTGRESQL_PREFIX)
                && Boolean.getBoolean("stuntgres.jdbc.acceptPostgresqlUrls")
                ? POSTGRESQL_PREFIX.length() : 0;
    }

    /**
     * Parses a URL into new local properties linked to the caller's live defaults.
     *
     * @return the parsed properties, or null for a foreign or malformed URL
     * @throws NullPointerException when url is null
     */
    public static Properties parse(String url, Properties defaults) {
        int prefixLength = prefixLength(url);
        if (prefixLength == 0 || !validPercents(url, prefixLength)) {
            return null;
        }
        int question = url.indexOf('?');
        String location = url.substring(prefixLength, question < 0 ? url.length() : question);
        Properties result = new Properties(defaults);
        try {
            if (!location.startsWith("//") || location.equals("//") || location.equals("///")) {
                result.setProperty("PGHOST", "localhost");
                result.setProperty("PGPORT", "5432");
                if (location.isEmpty()) {
                    if (question < 0) {
                        result.setProperty("PGDBNAME", "");
                    }
                } else if (!location.equals("//") && !location.equals("///")) {
                    if (location.indexOf('/') >= 0) {
                        return null;
                    }
                    result.setProperty("PGDBNAME", decode(location));
                }
            } else {
                int slash = location.indexOf('/', 2);
                if (slash < 0 || location.indexOf('/', slash + 1) >= 0) {
                    return null;
                }
                addHosts(result, location.substring(2, slash));
                if (slash + 1 < location.length()) {
                    result.setProperty("PGDBNAME", decode(location.substring(slash + 1)));
                }
            }
            if (question >= 0) {
                int start = question + 1;
                while (start < url.length()) {
                    int end = url.indexOf('&', start);
                    if (end < 0) {
                        end = url.length();
                    }
                    if (end > start) {
                        int equals = start;
                        while (equals < end && url.charAt(equals) != '=') {
                            equals++;
                        }
                        if (equals == end) {
                            result.setProperty(decode(url.substring(start, end)), "");
                        } else {
                            result.setProperty(decode(url.substring(start, equals)),
                                    decode(url.substring(equals + 1, end)));
                        }
                    }
                    start = end + 1;
                }
            }
        } catch (IllegalArgumentException malformedEncoding) {
            return null;
        }
        return validPorts(result) ? result : null;
    }

    private static void addHosts(Properties result, String list) {
        StringBuilder hosts = new StringBuilder();
        StringBuilder ports = new StringBuilder();
        int listEnd = logicalEnd(list);
        int start = 0;
        while (start < listEnd || list.isEmpty()) {
            int end = list.indexOf(',', start);
            if (end < 0 || end >= listEnd) {
                end = listEnd;
            }
            String entry = list.substring(start, end);
            int colon = entry.lastIndexOf(':');
            if (start > 0) {
                hosts.append(',');
                ports.append(',');
            }
            if (colon > entry.lastIndexOf(']')) {
                hosts.append(colon == 0 ? "localhost" : entry.substring(0, colon));
                ports.append(entry, colon + 1, entry.length());
            } else {
                hosts.append(entry);
                ports.append("5432");
            }
            if (end == listEnd) {
                break;
            }
            start = end + 1;
        }
        result.setProperty("PGHOST", hosts.toString());
        result.setProperty("PGPORT", ports.toString());
    }

    private static boolean validPorts(Properties properties) {
        String hosts = properties.getProperty("PGHOST");
        String ports = properties.getProperty("PGPORT");
        int hostEnd = logicalEnd(hosts);
        int hostCount = hosts.isEmpty() || hostEnd > 0 ? 1 : 0;
        for (int i = 0; i < hostEnd; i++) {
            if (hosts.charAt(i) == ',') {
                hostCount++;
            }
        }
        int portEnd = logicalEnd(ports);
        if (portEnd == 0 && !ports.isEmpty()) {
            return hostCount == 0;
        }
        int portCount = 0;
        int start = 0;
        try {
            while (true) {
                int end = start;
                while (end < portEnd && ports.charAt(end) != ',') {
                    end++;
                }
                int port = Integer.parseInt(ports, start, end, 10);
                if (port < 1 || port > 65535) {
                    return false;
                }
                portCount++;
                if (end == portEnd) {
                    return hostCount == portCount;
                }
                start = end + 1;
            }
        } catch (NumberFormatException invalidPort) {
            return false;
        }
    }

    private static int logicalEnd(String fields) {
        int end = fields.length();
        while (end > 0 && fields.charAt(end - 1) == ',') {
            end--;
        }
        return end;
    }

    private static String decode(String text) {
        return URLDecoder.decode(text, StandardCharsets.UTF_8);
    }

    private static boolean validPercents(String url, int prefixLength) {
        for (int i = prefixLength; i < url.length(); i++) {
            if (url.charAt(i) == '%') {
                if (i + 2 >= url.length() || !hex(url.charAt(i + 1)) || !hex(url.charAt(i + 2))) {
                    return false;
                }
                i += 2;
            }
        }
        return true;
    }

    private static boolean hex(char c) {
        return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F';
    }
}
