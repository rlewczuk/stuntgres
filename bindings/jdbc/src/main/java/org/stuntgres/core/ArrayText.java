package org.stuntgres.core;

import java.sql.SQLException;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Parsing the server's array text, for example <code>{1,NULL,"a b"}</code> (design section 9.1). */
public final class ArrayText {
    private final String text;
    private final char delimiter;
    private int position;

    private ArrayText(String text, char delimiter) {
        this.text = text;
        this.delimiter = delimiter;
    }

    /**
     * Parses array text into its elements.
     *
     * @param text the column text; bounds such as "[0:2]=" before the first brace are
     *        skipped
     * @param delimiter the element delimiter of the element type
     * @return the elements of the outer array: a String for an element, null for an
     *         unquoted NULL, an Object[] for a nested array
     * @throws SQLException with SQLState 22000 when the text is not array text
     */
    public static Object[] parse(String text, char delimiter) throws SQLException {
        ArrayText parser = new ArrayText(text, delimiter);
        if (text.startsWith("[")) {
            parser.position = text.indexOf('=') + 1;
        }
        if (parser.position >= text.length() || text.charAt(parser.position) != '{') {
            throw parser.malformed();
        }
        Object[] elements = parser.array();
        if (parser.position != text.length()) {
            throw parser.malformed();
        }
        return elements;
    }

    private PSQLException malformed() {
        return new PSQLException("Cannot read \"" + text + "\" as an array.", PSQLState.DATA_ERROR);
    }

    /**
     * Splits column text the way pgjdbc's array decoder reads it; unlike
     * {@link #parse(String,char)} it accepts text without outer braces and does not raise
     * 22000.
     *
     * @param text the column text
     * @param delimiter the element delimiter of the element type
     * @return the elements of the outer list: a String for an element, null for an
     *         unquoted NULL, an Object[] for a nested list
     */
    public static Object[] splitElements(String text, char delimiter) {
        char[] chars = text.toCharArray();
        List<Object> outer = new ArrayList<>();
        List<List<Object>> stack = new ArrayList<>();
        List<Object> current = outer;
        StringBuilder buffer = null;
        boolean insideString = false;
        boolean wasInsideString = false;
        int start = 0;
        if (chars[0] == '[') {
            while (chars[start] != '=') {
                start++;
            }
            start++;
        }
        for (int i = start; i < chars.length; i++) {
            if (chars[i] == '\\') {
                i++;
            } else if (!insideString && chars[i] == '{') {
                if (stack.isEmpty()) {
                    stack.add(outer);
                    current = outer;
                } else {
                    List<Object> nested = new ArrayList<>();
                    stack.get(stack.size() - 1).add(nested);
                    stack.add(nested);
                    current = nested;
                }
                buffer = new StringBuilder();
                continue;
            } else if (chars[i] == '"') {
                insideString = !insideString;
                wasInsideString = true;
                continue;
            } else if (!insideString && isSpace(chars[i])) {
                continue;
            } else if ((!insideString && (chars[i] == delimiter || chars[i] == '}'))
                    || i == chars.length - 1) {
                if (chars[i] != '"' && chars[i] != '}' && chars[i] != delimiter
                        && buffer != null) {
                    buffer.append(chars[i]);
                }
                String element = buffer == null ? null : buffer.toString();
                if (element != null && (!element.isEmpty() || wasInsideString)) {
                    current.add(!wasInsideString && "NULL".equals(element) ? null : element);
                }
                wasInsideString = false;
                buffer = new StringBuilder();
                if (chars[i] == '}') {
                    stack.remove(stack.size() - 1);
                    if (!stack.isEmpty()) {
                        current = stack.get(stack.size() - 1);
                    }
                    buffer = null;
                }
                continue;
            }
            if (buffer != null) {
                buffer.append(chars[i]);
            }
        }
        return toArray(outer);
    }

    private static Object[] toArray(List<?> elements) {
        Object[] result = elements.toArray();
        for (int i = 0; i < result.length; i++) {
            if (result[i] instanceof List<?> nested) {
                result[i] = toArray(nested);
            }
        }
        return result;
    }

    private static boolean isSpace(char c) {
        return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == 0x0B;
    }

    /** Parses from an opening brace through its closing brace. */
    private Object[] array() throws SQLException {
        List<Object> elements = new ArrayList<>();
        position++;
        while (true) {
            while (position < text.length() && isSpace(text.charAt(position))) {
                position++;
            }
            if (position >= text.length()) {
                throw malformed();
            }
            char c = text.charAt(position);
            if (c == '{') {
                elements.add(array());
            } else if (c != delimiter && c != '}') {
                element(elements);
            }
            while (position < text.length() && isSpace(text.charAt(position))) {
                position++;
            }
            if (position >= text.length()) {
                throw malformed();
            }
            c = text.charAt(position++);
            if (c == '}') {
                return elements.toArray();
            }
            if (c != delimiter) {
                throw malformed();
            }
        }
    }

    /** Reads one element up to the delimiter or closing brace that follows it. */
    private void element(List<Object> elements) throws SQLException {
        StringBuilder value = new StringBuilder();
        boolean quoted = false;
        boolean inQuotes = false;
        while (true) {
            if (position >= text.length()) {
                throw malformed();
            }
            char c = text.charAt(position);
            if (c == '\\' && position + 1 < text.length()) {
                value.append(text.charAt(position + 1));
                position += 2;
            } else if (c == '"') {
                inQuotes = !inQuotes;
                quoted = true;
                position++;
            } else if (!inQuotes && (c == delimiter || c == '}')) {
                break;
            } else {
                if (inQuotes || !isSpace(c)) {
                    value.append(c);
                }
                position++;
            }
        }
        String element = value.toString();
        elements.add(!quoted && element.equals("NULL") ? null : element);
    }

    /**
     * Returns the number of dimensions of parsed elements.
     *
     * @param elements the result of {@link #parse}
     * @return 1 for a flat or empty array, more for nested arrays
     */
    public static int dimensions(Object[] elements) {
        int dimensions = 1;
        Object[] level = elements;
        while (level.length > 0 && level[0] instanceof Object[]) {
            level = (Object[]) level[0];
            dimensions++;
        }
        return dimensions;
    }
}
