package org.stuntgres.util;

import java.io.Serializable;
import java.util.function.IntFunction;

/** An immutable snapshot of a server error or notice's diagnostic fields. */
public class ServerErrorMessage implements Serializable {
    private static final long serialVersionUID = 1L;

    private final String severity;
    private final String sqlState;
    private final String message;
    private final String detail;
    private final String hint;
    private final String positionText;
    private final int position;
    private final int internalPosition;
    private final String internalQuery;
    private final String where;
    private final String schema;
    private final String table;
    private final String column;
    private final String datatype;
    private final String constraint;
    private final String file;
    private final int line;
    private final String routine;

    /**
     * Reads each of the 18 diagnostic codes once without retaining the field provider.
     *
     * @param fieldByCode maps a diagnostic code to its text, or null when absent
     */
    public ServerErrorMessage(IntFunction<String> fieldByCode) {
        severity = fieldByCode.apply('S');
        fieldByCode.apply('V');
        sqlState = fieldByCode.apply('C');
        message = fieldByCode.apply('M');
        detail = fieldByCode.apply('D');
        hint = fieldByCode.apply('H');
        positionText = fieldByCode.apply('P');
        position = parseNumber(positionText);
        internalPosition = parseNumber(fieldByCode.apply('p'));
        internalQuery = fieldByCode.apply('q');
        where = fieldByCode.apply('W');
        schema = fieldByCode.apply('s');
        table = fieldByCode.apply('t');
        column = fieldByCode.apply('c');
        datatype = fieldByCode.apply('d');
        constraint = fieldByCode.apply('n');
        file = fieldByCode.apply('F');
        line = parseNumber(fieldByCode.apply('L'));
        routine = fieldByCode.apply('R');
    }

    /** Returns the SQLState, or null when absent. */
    public String getSQLState() {
        return sqlState;
    }

    /** Returns the primary message, or null when absent. */
    public String getMessage() {
        return message;
    }

    /** Returns the localized severity, or null when absent. */
    public String getSeverity() {
        return severity;
    }

    /** Returns the detail, or null when absent. */
    public String getDetail() {
        return detail;
    }

    /** Returns the hint, or null when absent. */
    public String getHint() {
        return hint;
    }

    /** Returns the statement position, or zero when absent or invalid. */
    public int getPosition() {
        return position;
    }

    /** Returns the execution context, or null when absent. */
    public String getWhere() {
        return where;
    }

    /** Returns the schema name, or null when absent. */
    public String getSchema() {
        return schema;
    }

    /** Returns the table name, or null when absent. */
    public String getTable() {
        return table;
    }

    /** Returns the column name, or null when absent. */
    public String getColumn() {
        return column;
    }

    /** Returns the datatype name, or null when absent. */
    public String getDatatype() {
        return datatype;
    }

    /** Returns the constraint name, or null when absent. */
    public String getConstraint() {
        return constraint;
    }

    /** Returns the source file, or null when absent. */
    public String getFile() {
        return file;
    }

    /** Returns the source line, or zero when absent or invalid. */
    public int getLine() {
        return line;
    }

    /** Returns the source routine, or null when absent. */
    public String getRoutine() {
        return routine;
    }

    /** Returns the internal query, or null when absent. */
    public String getInternalQuery() {
        return internalQuery;
    }

    /** Returns the internal query position, or zero when absent or invalid. */
    public int getInternalPosition() {
        return internalPosition;
    }

    /** Returns severity and primary message followed by present diagnostic detail lines. */
    @Override
    public String toString() {
        StringBuilder text = primaryMessage();
        appendField(text, "Detail", detail);
        appendField(text, "Hint", hint);
        appendField(text, "Position", positionText);
        appendField(text, "Where", where);
        return text.toString();
    }

    /** Returns only the severity and primary message, without diagnostic detail lines. */
    public String getNonSensitiveErrorMessage() {
        return primaryMessage().toString();
    }

    private StringBuilder primaryMessage() {
        StringBuilder text = new StringBuilder();
        if (severity != null) {
            text.append(severity).append(": ");
        }
        if (message != null) {
            text.append(message);
        }
        return text;
    }

    private static void appendField(StringBuilder text, String label, String value) {
        if (value != null) {
            text.append("\n  ").append(label).append(": ").append(value);
        }
    }

    private static int parseNumber(String value) {
        if (value == null) {
            return 0;
        }
        try {
            return Integer.parseInt(value);
        } catch (NumberFormatException invalid) {
            return 0;
        }
    }
}
