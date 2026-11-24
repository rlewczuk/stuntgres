package org.stuntgres.jdbc;

/** Immutable catalog metadata for a result column. */
final class ColumnInfo {
    final String schema;
    final String table;
    final String column;
    final int nullable;
    final boolean autoIncrement;

    ColumnInfo(String schema, String table, String column, int nullable, boolean autoIncrement) {
        this.schema = schema;
        this.table = table;
        this.column = column;
        this.nullable = nullable;
        this.autoIncrement = autoIncrement;
    }
}
