package org.stuntgres.core;

import java.io.IOException;
import java.io.InputStream;
import java.util.Properties;

/** Loads the packaged driver version once and parses major/minor version numbers. */
public final class DriverVersion {
    private static final String VERSION_RESOURCE = "/org/stuntgres/version.properties";
    private static final String VERSION;
    private static final int MAJOR;
    private static final int MINOR;

    static {
        Properties properties = new Properties();
        try (InputStream resource = DriverVersion.class.getResourceAsStream(VERSION_RESOURCE)) {
            if (resource == null) {
                throw new IllegalStateException("Missing " + VERSION_RESOURCE);
            }
            properties.load(resource);
        } catch (IOException failure) {
            throw new IllegalStateException("Cannot read " + VERSION_RESOURCE, failure);
        }
        String text = properties.getProperty("version");
        if (text == null || text.isBlank()) {
            throw new IllegalStateException("Missing or blank version in " + VERSION_RESOURCE);
        }
        int[] parts = majorMinor(text);
        if (parts == null) {
            throw new IllegalStateException(
                    "Malformed version in " + VERSION_RESOURCE + ": " + text);
        }
        VERSION = text;
        MAJOR = parts[0];
        MINOR = parts[1];
    }

    private DriverVersion() {
    }

    /** Returns the full packaged driver version string. */
    public static String version() {
        return VERSION;
    }

    /** Returns the parsed driver major version number. */
    public static int major() {
        return MAJOR;
    }

    /** Returns the parsed driver minor version number. */
    public static int minor() {
        return MINOR;
    }

    /**
     * Parses the major and minor number at the start of a version text.
     *
     * @param version the version text, or null
     * @return the two numbers, or null when the text does not start with
     *         {@code <digits>.<digits>}
     */
    public static int[] majorMinor(String version) {
        if (version == null) {
            return null;
        }
        int dot = version.indexOf('.');
        if (dot <= 0) {
            return null;
        }
        for (int i = 0; i < dot; i++) {
            if (!isDigit(version.charAt(i))) {
                return null;
            }
        }
        int end = dot + 1;
        while (end < version.length() && isDigit(version.charAt(end))) {
            end++;
        }
        if (end == dot + 1) {
            return null;
        }
        try {
            int major = Integer.parseInt(version, 0, dot, 10);
            int minor = Integer.parseInt(version, dot + 1, end, 10);
            return new int[] {major, minor};
        } catch (NumberFormatException overflow) {
            return null;
        }
    }

    private static boolean isDigit(char c) {
        return c >= '0' && c <= '9';
    }
}
