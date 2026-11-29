package org.stuntgres.pq;

import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.Map;

/** Builds owned, connection-free pq values for JDBC consumer tests. */
public final class PqFixtures {
    private PqFixtures() {
    }

    /**
     * Builds a fatal error with the supplied diagnostic fields and library message.
     * @param fields diagnostic code to value; null values are omitted, empty values retained
     * @param message the library-formatted message, including any trailing line feeds
     * @return an independent error result
     */
    public static PqResult error(Map<Character, String> fields, String message) {
        return result(ExecStatus.FATAL_ERROR, "", "", pack(fields), message);
    }

    /**
     * Builds a notice with the supplied diagnostic fields and library message.
     * @param fields diagnostic code to value; null values are omitted, empty values retained
     * @param message the library-formatted message, including any trailing line feeds
     * @return an independent notice
     */
    public static PqNotice notice(Map<Character, String> fields, String message) {
        return new PqNotice(pack(fields), utf8(message));
    }

    /**
     * Builds text tuples with synthetic metadata: no table provenance and unknown type size.
     * @param names column names
     * @param typeOids type OIDs, one per column
     * @param typeModifiers type modifiers, one per column
     * @param values row-major values; null means SQL NULL, not empty text
     * @return an owned tuple result with a synthetic SELECT tag and decimal tuple count
     */
    public static PqResult rows(String[] names, int[] typeOids, int[] typeModifiers,
            String[][] values) {
        ByteArrayOutputStream nameBytes = new ByteArrayOutputStream();
        int[] metadata = new int[names.length * 7];
        for (int column = 0; column < names.length; column++) {
            nameBytes.writeBytes(utf8(names[column]));
            int base = column * 7;
            metadata[base] = nameBytes.size();
            metadata[base + 3] = typeOids[column];
            metadata[base + 4] = -1;
            metadata[base + 5] = typeModifiers[column];
        }
        ByteArrayOutputStream data = new ByteArrayOutputStream();
        int[] ends = new int[values.length * names.length];
        int cell = 0;
        for (String[] row : values) {
            for (int column = 0; column < names.length; column++) {
                String value = row[column];
                if (value != null) {
                    data.writeBytes(utf8(value));
                }
                ends[cell++] = value == null ? ~data.size() : data.size();
            }
        }
        String count = Integer.toString(values.length);
        return new PqResult(ExecStatus.TUPLES_OK, utf8("SELECT " + count), utf8(count), 0,
                names.length, values.length, nameBytes.toByteArray(), metadata,
                data.toByteArray(), ends, new int[0], new byte[0], new byte[0], false);
    }

    /**
     * Builds a command result without rows or diagnostics.
     * @param tag the command tag
     * @param tuples affected-row text, possibly empty
     * @return an independent command result
     */
    public static PqResult command(String tag, String tuples) {
        return result(ExecStatus.COMMAND_OK, tag, tuples, new byte[0], "");
    }

    /**
     * Builds an empty-query result, distinct from a command or zero-row tuple result.
     * @return an independent empty-query result
     */
    public static PqResult empty() {
        return result(ExecStatus.EMPTY_QUERY, "", "", new byte[0], "");
    }

    private static PqResult result(int status, String tag, String tuples, byte[] fields,
            String message) {
        return new PqResult(status, utf8(tag), utf8(tuples), 0, 0, 0, new byte[0],
                new int[0], new byte[0], new int[0], new int[0], fields, utf8(message),
                false);
    }

    private static byte[] pack(Map<Character, String> fields) {
        ByteArrayOutputStream packed = new ByteArrayOutputStream();
        for (char code : "SVCMDHPpqWstcdnFLR".toCharArray()) {
            String value = fields.get(code);
            if (value != null) {
                packed.write(code);
                packed.writeBytes(utf8(value));
                packed.write(0);
            }
        }
        return packed.toByteArray();
    }

    private static byte[] utf8(String text) {
        return text.getBytes(StandardCharsets.UTF_8);
    }
}
