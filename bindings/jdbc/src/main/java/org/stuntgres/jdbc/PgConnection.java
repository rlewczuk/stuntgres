package org.stuntgres.jdbc;

import java.sql.Connection;
import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.PGConnection;

/** Stuntgres implementation of a JDBC connection. */
public final class PgConnection extends ConnFeatures implements Connection, PGConnection {
    /**
     * Creates a connection from the parsed connection properties and JDBC URL.
     *
     * @param info the parsed connection properties
     * @param url the JDBC URL
     * @throws SQLException if opening the connection fails
     */
    public PgConnection(Properties info, String url) throws SQLException {
        super(info, url);
    }
}
