package org.stuntgres.jdbc;

import java.io.InputStream;
import java.io.OutputStream;
import java.io.Reader;
import java.io.Writer;
import java.sql.SQLException;
import java.sql.SQLXML;
import javax.xml.transform.Result;
import javax.xml.transform.Source;

/** Stub of a connection's SQLXML value; owned by XML-02A-SQLXML. */
public class PgSQLXML implements SQLXML {
    PgSQLXML(ConnXml connection) {
    }

    PgSQLXML(ConnXml connection, String data) {
    }

    @Override
    public void free() throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "free()");
    }

    @Override
    public InputStream getBinaryStream() throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "getBinaryStream()");
    }

    @Override
    public OutputStream setBinaryStream() throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "setBinaryStream()");
    }

    @Override
    public Reader getCharacterStream() throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "getCharacterStream()");
    }

    @Override
    public Writer setCharacterStream() throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "setCharacterStream()");
    }

    @Override
    public String getString() throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "getString()");
    }

    @Override
    public void setString(String value) throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "setString(String)");
    }

    @Override
    public <T extends Source> T getSource(Class<T> sourceClass) throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "getSource(Class)");
    }

    @Override
    public <T extends Result> T setResult(Class<T> resultClass) throws SQLException {
        throw Errors.notImplemented(PgSQLXML.class, "setResult(Class)");
    }
}