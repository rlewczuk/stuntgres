package org.stuntgres.jdbc;

/** SQL identifier text that the driver writes itself. */
final class Identifiers {
    private Identifiers() {
    }

    static String quote(String name) {
        return '"' + name.replace("\"", "\"\"") + '"';
    }
}
