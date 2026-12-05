package org.stuntgres.jdbc;

import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.RowIdLifetime;
import java.sql.SQLException;

/** Stuntgres implementation of JDBC database metadata. */
public final class PgDatabaseMetaData extends DbmdUdt implements DatabaseMetaData {
    PgDatabaseMetaData(PgConnection connection) {
        super(connection);
    }

    @Override
    public ResultSet getSuperTypes(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getSuperTypes(String, String, String)");
    }

    @Override
    public ResultSet getSuperTables(String arg0, String arg1, String arg2) throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getSuperTables(String, String, String)");
    }

    @Override
    public ResultSet getAttributes(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getAttributes(String, String, String, String)");
    }

    @Override
    public RowIdLifetime getRowIdLifetime() throws SQLException {
        throw Errors.notImplemented(PgDatabaseMetaData.class, "getRowIdLifetime()");
    }

    @Override
    public ResultSet getPseudoColumns(String arg0, String arg1, String arg2, String arg3)
            throws SQLException {
        throw Errors.notImplemented(
                PgDatabaseMetaData.class, "getPseudoColumns(String, String, String, String)");
    }
}
