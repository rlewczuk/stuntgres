package org.stuntgres.pq;

import java.nio.charset.StandardCharsets;

/** Text crossing the native boundary: always UTF-8 bytes with a length. */
final class PqText {
    private static final byte[] EMPTY = new byte[0];

    private PqText() {
    }

    /**
     * Encodes text for a library argument that is a C string.
     *
     * @param text the text, not null
     * @param what names the argument in the error message
     * @return the UTF-8 bytes; an unpaired surrogate becomes {@code '?'}
     * @throws PqException kind BAD_ARGUMENT when the text contains U+0000
     */
    static byte[] cstring(String text, String what) throws PqException {
        if (text.indexOf('\0') >= 0) {
            throw new PqException(PqException.BAD_ARGUMENT,
                what + " contains a NUL character");
        }
        return text.isEmpty() ? EMPTY : text.getBytes(StandardCharsets.UTF_8);
    }

    /**
     * Checks a byte value that the library reads as a C string.
     *
     * @param value the bytes, not null
     * @param what names the argument in the error message
     * @throws PqException kind BAD_ARGUMENT when a byte is zero
     */
    static void checkNoNul(byte[] value, String what) throws PqException {
        for (byte b : value) {
            if (b == 0) {
                throw new PqException(PqException.BAD_ARGUMENT,
                    what + " contains a NUL character");
            }
        }
    }

    /**
     * Decodes UTF-8 bytes; a malformed sequence becomes U+FFFD.
     *
     * @param bytes the buffer
     * @param offset first byte
     * @param length number of bytes
     * @return the text
     */
    static String decode(byte[] bytes, int offset, int length) {
        return length == 0 ? "" : new String(bytes, offset, length, StandardCharsets.UTF_8);
    }

    /**
     * Extracts one field from the packed form the shim produces for errors and
     * notices: for every field its code byte, its UTF-8 value and one zero byte.
     *
     * @param packed the packed fields
     * @param code a field code, one of the constants of {@code DiagField}
     * @return the value, or null when the field is absent
     */
    static String field(byte[] packed, int code) {
        int i = 0;
        while (i < packed.length) {
            int end = i + 1;
            while (end < packed.length && packed[end] != 0) {
                end++;
            }
            if (packed[i] == (byte) code) {
                return decode(packed, i + 1, end - i - 1);
            }
            i = end + 1;
        }
        return null;
    }

    /** Removes trailing line feeds, as library messages end with one. */
    static String trimNewlines(String text) {
        int end = text.length();
        while (end > 0 && text.charAt(end - 1) == '\n') {
            end--;
        }
        return text.substring(0, end);
    }
}
