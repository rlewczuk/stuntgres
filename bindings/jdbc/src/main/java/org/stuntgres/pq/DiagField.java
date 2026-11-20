package org.stuntgres.pq;

import java.lang.annotation.Native;

/** Error and notice field codes ({@code SPG_DIAG_*}). */
public final class DiagField {
    /** Severity, possibly localized. */
    @Native public static final int SEVERITY = 'S';
    /** Severity, never localized. */
    @Native public static final int SEVERITY_NONLOCALIZED = 'V';
    /** SQLSTATE code. */
    @Native public static final int SQLSTATE = 'C';
    /** Primary message. */
    @Native public static final int MESSAGE_PRIMARY = 'M';
    /** Detail message. */
    @Native public static final int MESSAGE_DETAIL = 'D';
    /** Hint. */
    @Native public static final int MESSAGE_HINT = 'H';
    /** Error position in the statement, counted in characters from 1. */
    @Native public static final int STATEMENT_POSITION = 'P';
    /** Error position in the internal query. */
    @Native public static final int INTERNAL_POSITION = 'p';
    /** Text of the internal query. */
    @Native public static final int INTERNAL_QUERY = 'q';
    /** Context lines. */
    @Native public static final int CONTEXT = 'W';
    /** Schema name. */
    @Native public static final int SCHEMA_NAME = 's';
    /** Table name. */
    @Native public static final int TABLE_NAME = 't';
    /** Column name. */
    @Native public static final int COLUMN_NAME = 'c';
    /** Data type name. */
    @Native public static final int DATATYPE_NAME = 'd';
    /** Constraint name. */
    @Native public static final int CONSTRAINT_NAME = 'n';
    /** Source file of the server. */
    @Native public static final int SOURCE_FILE = 'F';
    /** Source line of the server. */
    @Native public static final int SOURCE_LINE = 'L';
    /** Source function of the server. */
    @Native public static final int SOURCE_FUNCTION = 'R';

    private DiagField() {
    }
}
