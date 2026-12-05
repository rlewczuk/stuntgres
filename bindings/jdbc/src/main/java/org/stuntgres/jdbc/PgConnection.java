package org.stuntgres.jdbc;

import java.sql.Blob;
import java.sql.Clob;
import java.sql.Connection;
import java.sql.NClob;
import java.sql.SQLException;
import java.sql.Struct;
import java.util.Properties;
import org.stuntgres.PGConnection;
import org.stuntgres.pq.PqException;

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

    @Override
    public Clob createClob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createClob()");
    }

    @Override
    public Blob createBlob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createBlob()");
    }

    @Override
    public NClob createNClob() throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createNClob()");
    }

    @Override
    public Struct createStruct(String arg0, Object[] arg1) throws SQLException {
        throw Errors.notImplemented(PgConnection.class, "createStruct(String, Object[])");
    }

    /** Returns a {@link org.stuntgres.pq.TransactionStatus} constant for the connection. */
    @Override
    public int transactionStatus() throws SQLException {
        lock.lock();
        try {
            return pq().transactionStatus();
        } catch (PqException e) {
            throw failure(e);
        } finally {
            lock.unlock();
        }
    }
}
