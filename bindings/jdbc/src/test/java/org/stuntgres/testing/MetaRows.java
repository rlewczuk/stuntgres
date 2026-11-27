package org.stuntgres.testing;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.sql.ResultSet;
import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.regex.Pattern;

/** Renders and compares JDBC metadata rows with class-path expectations. */
public final class MetaRows {
    private final String database;
    private final String user;
    private final List<Mask> masks = new ArrayList<>();
    private final Set<String> maskedColumns = new HashSet<>();
    private final List<Filter> filters = new ArrayList<>();

    private record Mask(Pattern pattern, String replacement) {}

    private record Filter(String label, Set<String> values) {}

    private MetaRows(String database, String user) {
        this.database = database;
        this.user = user;
    }

    /** Creates a renderer that masks whole cells matching the database or user name. */
    public static MetaRows of(TestDatabase db) {
        return new MetaRows(db.name(), db.user());
    }

    /** Adds a regex replacement for non-null values after the database and user masks. */
    public MetaRows mask(String regex, String replacement) {
        masks.add(new Mask(Pattern.compile(regex), replacement));
        return this;
    }

    /** Replaces non-null values of the named column with {@code *} after other masks. */
    public MetaRows maskColumn(String label) {
        maskedColumns.add(label);
        return this;
    }

    /** Keeps only rows whose raw value in the named column matches an allowed value. */
    public MetaRows keep(String label, String... values) {
        filters.add(new Filter(label, new HashSet<>(Arrays.asList(values))));
        return this;
    }

    /** Renders the labels, types and rows in result-set order, then closes the result set. */
    public String render(ResultSet rs) throws SQLException {
        try (rs) {
            ResultSetMetaData metadata = rs.getMetaData();
            int count = metadata.getColumnCount();
            StringBuilder out = new StringBuilder();
            for (int i = 1; i <= count; i++) {
                if (i > 1) {
                    out.append('|');
                }
                out.append(metadata.getColumnLabel(i)).append(':')
                        .append(metadata.getColumnType(i));
            }

            boolean[] redact = maskedColumns.isEmpty() ? null : new boolean[count];
            for (String label : maskedColumns) {
                redact[rs.findColumn(label) - 1] = true;
            }
            int[] filterColumns = new int[filters.size()];
            for (int i = 0; i < filterColumns.length; i++) {
                filterColumns[i] = rs.findColumn(filters.get(i).label()) - 1;
            }

            String[] raw = new String[count];
            while (rs.next()) {
                for (int i = 0; i < count; i++) {
                    raw[i] = rs.getString(i + 1);
                }
                if (!matchesFilters(raw, filterColumns)) {
                    continue;
                }
                out.append('\n');
                for (int i = 0; i < count; i++) {
                    if (i > 0) {
                        out.append('|');
                    }
                    appendValue(out, raw[i], redact != null && redact[i]);
                }
            }
            return out.toString();
        }
    }

    private boolean matchesFilters(String[] raw, int[] columns) {
        for (int i = 0; i < columns.length; i++) {
            if (!filters.get(i).values().contains(raw[columns[i]])) {
                return false;
            }
        }
        return true;
    }

    private void appendValue(StringBuilder out, String value, boolean redact) {
        if (value == null) {
            out.append("null");
            return;
        }
        if (value.equals(database)) {
            value = "<db>";
        } else if (value.equals(user)) {
            value = "<user>";
        }
        for (int i = 0; i < masks.size(); i++) {
            Mask mask = masks.get(i);
            value = mask.pattern().matcher(value).replaceAll(mask.replacement());
        }
        if (redact) {
            value = "*";
        }
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            switch (c) {
                case '\\', '|' -> out.append('\\').append(c);
                case '\n' -> out.append("\\n");
                case '\r' -> {
                    out.append("\\n");
                    if (i + 1 < value.length() && value.charAt(i + 1) == '\n') {
                        i++;
                    }
                }
                default -> out.append(c);
            }
        }
    }

    /** Compares the result with the named UTF-8 resource section and reports both texts. */
    public void assertSection(String resource, String section, ResultSet rs)
            throws SQLException, IOException {
        String actual = render(rs);
        String expected = readSection(resource, section);
        if (!actual.equals(expected)) {
            throw new AssertionError("Metadata rows differ for " + resource + " section " + section
                    + "\nExpected:\n" + (expected == null ? "<missing section>" : expected)
                    + "\nActual:\n" + actual);
        }
    }

    private static String readSection(String resource, String section) throws IOException {
        InputStream stream = MetaRows.class.getResourceAsStream(resource);
        if (stream == null) {
            throw new IOException("Missing metadata expectation resource: " + resource);
        }
        try (BufferedReader reader = new BufferedReader(
                new InputStreamReader(stream, StandardCharsets.UTF_8))) {
            String marker = "== " + section;
            String line;
            while ((line = reader.readLine()) != null) {
                if (line.equals(marker)) {
                    StringBuilder expected = new StringBuilder();
                    String separator = "";
                    while ((line = reader.readLine()) != null && !line.startsWith("== ")) {
                        expected.append(separator).append(line);
                        separator = "\n";
                    }
                    return expected.toString();
                }
            }
            return null;
        }
    }
}
