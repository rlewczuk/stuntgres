package org.stuntgres.pq;

/** Builds a libpq connection string of {@code keyword='value'} pairs. */
public final class Conninfo {
    private final StringBuilder text = new StringBuilder();

    /** Creates an empty connection string. */
    public Conninfo() {
    }

    /**
     * Appends a keyword with its value, quoted so that any value is taken literally.
     *
     * @param keyword a libpq keyword, for example {@code "dbname"}
     * @param value the value; may be empty
     * @return this object
     */
    public Conninfo add(String keyword, String value) {
        if (text.length() > 0) {
            text.append(' ');
        }
        text.append(keyword).append("='");
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (c == '\'' || c == '\\') {
                text.append('\\');
            }
            text.append(c);
        }
        text.append('\'');
        return this;
    }

    /**
     * Returns the connection string.
     *
     * @return for example {@code host='h' dbname='it\'s'}
     */
    @Override
    public String toString() {
        return text.toString();
    }
}
