package org.stuntgres.pq;

import java.util.Objects;

/**
 * One result of a command, copied out of native memory: status, command tag, field
 * descriptions, all values, parameter types of a describe result and error fields.
 * Immutable; any thread may read it.
 */
public final class PqResult {
    private static final int META = 7;

    private final int status;
    private final byte[] commandStatus;
    private final byte[] commandTuples;
    private final int oidValue;
    private final int columnCount;
    private final int rowCount;
    private final byte[] fieldNames;
    private final int[] fieldMeta;
    private final byte[] data;
    private final int[] ends;
    private final int[] paramTypes;
    private final byte[] errorFields;
    private final byte[] errorMessage;
    private final boolean suspended;

    /**
     * Called by the shim (sjni_result.c) and by tests; the arrays are owned by the new
     * object and never modified afterwards.
     */
    PqResult(int status, byte[] commandStatus, byte[] commandTuples, int oidValue,
            int columnCount, int rowCount, byte[] fieldNames, int[] fieldMeta, byte[] data,
            int[] ends, int[] paramTypes, byte[] errorFields, byte[] errorMessage,
            boolean suspended) {
        this.status = status;
        this.commandStatus = commandStatus;
        this.commandTuples = commandTuples;
        this.oidValue = oidValue;
        this.columnCount = columnCount;
        this.rowCount = rowCount;
        this.fieldNames = fieldNames;
        this.fieldMeta = fieldMeta;
        this.data = data;
        this.ends = ends;
        this.paramTypes = paramTypes;
        this.errorFields = errorFields;
        this.errorMessage = errorMessage;
        this.suspended = suspended;
    }

    /**
     * Returns the result status.
     *
     * @return a constant of {@link ExecStatus}
     */
    public int status() {
        return status;
    }

    /**
     * Returns the command tag.
     *
     * @return for example {@code "INSERT 0 1"}; empty when there is none
     */
    public String commandStatus() {
        return PqText.decode(commandStatus, 0, commandStatus.length);
    }

    /**
     * Returns the number of rows the command affected, as the library reports it.
     *
     * @return decimal digits, or an empty string for commands without a row count
     */
    public String commandTuples() {
        return PqText.decode(commandTuples, 0, commandTuples.length);
    }

    /**
     * Returns the OID of the inserted row.
     *
     * @return the OID as an unsigned value; 0 when there is none
     */
    public long oidValue() {
        return oidValue & 0xFFFFFFFFL;
    }

    /**
     * Returns the number of columns.
     *
     * @return the number of fields
     */
    public int columnCount() {
        return columnCount;
    }

    /**
     * Returns the number of rows.
     *
     * @return the number of tuples
     */
    public int rowCount() {
        return rowCount;
    }

    /**
     * Tells whether a portal execution stopped at its row limit.
     *
     * @return true when the library reports PortalSuspended, otherwise false
     */
    public boolean suspended() {
        return suspended;
    }

    private int meta(int column, int item) {
        Objects.checkIndex(column, columnCount);
        return fieldMeta[column * META + item];
    }

    /**
     * Returns a column name.
     *
     * @param column the column number, from 0
     * @return the name
     */
    public String fieldName(int column) {
        int end = meta(column, 0);
        int start = column == 0 ? 0 : fieldMeta[(column - 1) * META];
        return PqText.decode(fieldNames, start, end - start);
    }

    /**
     * Finds the first column with a name; the comparison is exact.
     *
     * @param name the column name
     * @return the column number, or -1
     */
    public int fieldIndex(String name) {
        for (int column = 0; column < columnCount; column++) {
            if (fieldName(column).equals(name)) {
                return column;
            }
        }
        return -1;
    }

    /**
     * Returns the OID of the table a column comes from.
     *
     * @param column the column number, from 0
     * @return the OID bits; 0 when the column is not a table column
     */
    public int tableOid(int column) {
        return meta(column, 1);
    }

    /**
     * Returns the attribute number of a column within its table.
     *
     * @param column the column number, from 0
     * @return the number from 1; 0 when the column is not a table column
     */
    public int tableColumn(int column) {
        return meta(column, 2);
    }

    /**
     * Returns the type OID of a column.
     *
     * @param column the column number, from 0
     * @return the OID bits
     */
    public int typeOid(int column) {
        return meta(column, 3);
    }

    /**
     * Returns the type size of a column.
     *
     * @param column the column number, from 0
     * @return the size in bytes; negative for a variable-length type
     */
    public int typeSize(int column) {
        return meta(column, 4);
    }

    /**
     * Returns the type modifier of a column.
     *
     * @param column the column number, from 0
     * @return the modifier; -1 when there is none
     */
    public int typeModifier(int column) {
        return meta(column, 5);
    }

    /**
     * Returns the format of a column.
     *
     * @param column the column number, from 0
     * @return 0 for text, 1 for binary
     */
    public int format(int column) {
        return meta(column, 6);
    }

    private int cell(int row, int column) {
        Objects.checkIndex(row, rowCount);
        Objects.checkIndex(column, columnCount);
        return row * columnCount + column;
    }

    private static int end(int mark) {
        return mark < 0 ? ~mark : mark;
    }

    /**
     * Tells whether a value is SQL NULL.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return true for NULL
     */
    public boolean isNull(int row, int column) {
        return ends[cell(row, column)] < 0;
    }

    /**
     * Returns the position of a value inside {@link #data()}.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the offset of its first byte
     */
    public int offset(int row, int column) {
        int cell = cell(row, column);
        return cell == 0 ? 0 : end(ends[cell - 1]);
    }

    /**
     * Returns the length of a value in bytes.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the length; 0 for NULL
     */
    public int length(int row, int column) {
        int cell = cell(row, column);
        return end(ends[cell]) - (cell == 0 ? 0 : end(ends[cell - 1]));
    }

    /**
     * Returns the buffer that holds every value. Callers must not modify it.
     *
     * @return the buffer
     */
    public byte[] data() {
        return data;
    }

    /**
     * Returns a copy of a value.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the bytes, or null for NULL
     */
    public byte[] bytes(int row, int column) {
        if (isNull(row, column)) {
            return null;
        }
        int start = offset(row, column);
        byte[] copy = new byte[length(row, column)];
        System.arraycopy(data, start, copy, 0, copy.length);
        return copy;
    }

    /**
     * Returns a value decoded as UTF-8.
     *
     * @param row the row number, from 0
     * @param column the column number, from 0
     * @return the text, or null for NULL
     */
    public String string(int row, int column) {
        if (isNull(row, column)) {
            return null;
        }
        return PqText.decode(data, offset(row, column), length(row, column));
    }

    /**
     * Returns the number of parameters of a described statement.
     *
     * @return the count; 0 for other results
     */
    public int parameterCount() {
        return paramTypes.length;
    }

    /**
     * Returns the type of a parameter of a described statement.
     *
     * @param index the parameter number, from 0
     * @return the OID bits
     */
    public int parameterType(int index) {
        return paramTypes[index];
    }

    /**
     * Returns a field of the error or notice this result carries.
     *
     * @param code a constant of {@link DiagField}
     * @return the value, or null when the field is absent
     */
    public String errorField(int code) {
        return PqText.field(errorFields, code);
    }

    /**
     * Returns the SQLSTATE of an error result.
     *
     * @return the five-character code, or null when the result is not an error
     */
    public String sqlState() {
        return errorField(DiagField.SQLSTATE);
    }

    /**
     * Returns the error message as the library formats it.
     *
     * @return the message without trailing line feeds; empty when there is no error
     */
    public String errorMessage() {
        return PqText.trimNewlines(PqText.decode(errorMessage, 0, errorMessage.length));
    }
}
