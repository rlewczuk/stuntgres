package org.stuntgres;

import java.sql.SQLException;

/** Stuntgres extensions to JDBC result-set metadata. */
public interface PGResultSetMetaData {
    /**
     * Returns the source column name before aliasing, or an empty string when there is no source.
     *
     * @param column the one-based column index
     * @return the base column name
     * @throws SQLException if the column is invalid or the catalog lookup fails
     */
    String getBaseColumnName(int column) throws SQLException;

    /**
     * Returns the source table name before aliasing, or an empty string when there is no source.
     *
     * @param column the one-based column index
     * @return the base table name
     * @throws SQLException if the column is invalid or the catalog lookup fails
     */
    String getBaseTableName(int column) throws SQLException;

    /**
     * Returns the source schema name, or an empty string when there is no source.
     *
     * @param column the one-based column index
     * @return the base schema name
     * @throws SQLException if the column is invalid or the catalog lookup fails
     */
    String getBaseSchemaName(int column) throws SQLException;

    /**
     * Returns the column's wire format (0 for text).
     *
     * @param column the one-based column index
     * @return the format code
     * @throws SQLException if the column is invalid
     */
    int getFormat(int column) throws SQLException;
}
