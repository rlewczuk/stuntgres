package org.stuntgres.jdbc;

import java.sql.DatabaseMetaData;

/** Stuntgres implementation of JDBC database metadata. */
public final class PgDatabaseMetaData extends DbmdUdt implements DatabaseMetaData {
    PgDatabaseMetaData(PgConnection connection) {
        super(connection);
    }
}
