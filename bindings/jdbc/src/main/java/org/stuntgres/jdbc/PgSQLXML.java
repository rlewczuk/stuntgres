package org.stuntgres.jdbc;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.Reader;
import java.io.StringReader;
import java.io.StringWriter;
import java.io.Writer;
import java.nio.charset.StandardCharsets;
import java.sql.SQLException;
import java.sql.SQLXML;
import java.util.concurrent.locks.ReentrantLock;
import javax.xml.transform.Result;
import javax.xml.transform.Source;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * A SQLXML value that is empty and writable once after {@code Connection.createSQLXML()},
 * or filled from a column, until it is freed.
 */
public class PgSQLXML implements SQLXML {
    private final ConnFactories connection;
    // The lock remains the value's guard after the connection closes.
    private final ReentrantLock lock;
    private String data;
    private boolean initialized;
    private boolean freed;
    private ByteArrayOutputStream binaryWriter;
    private StringWriter characterWriter;
    private Result result;                 // pending setResult, materialized by value()

    PgSQLXML(ConnFactories connection) {
        this.connection = connection;
        this.lock = connection.lock;
    }

    PgSQLXML(ConnFactories connection, String data) {
        this(connection);
        this.data = data;
        this.initialized = true;
    }

    @Override
    public void free() throws SQLException {
        lock.lock();
        try {
            freed = true;
            data = null;
            binaryWriter = null;
            characterWriter = null;
            result = null;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public InputStream getBinaryStream() throws SQLException {
        lock.lock();
        try {
            String text = value();
            return text == null ? null
                    : new ByteArrayInputStream(text.getBytes(StandardCharsets.UTF_8));
        } finally {
            lock.unlock();
        }
    }

    @Override
    public OutputStream setBinaryStream() throws SQLException {
        lock.lock();
        try {
            beginWrite();
            binaryWriter = new ByteArrayOutputStream();
            return binaryWriter;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Reader getCharacterStream() throws SQLException {
        lock.lock();
        try {
            String text = value();
            return text == null ? null : new StringReader(text);
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Writer setCharacterStream() throws SQLException {
        lock.lock();
        try {
            beginWrite();
            characterWriter = new StringWriter();
            return characterWriter;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public String getString() throws SQLException {
        lock.lock();
        try {
            return value();
        } finally {
            lock.unlock();
        }
    }

    @Override
    public void setString(String value) throws SQLException {
        lock.lock();
        try {
            beginWrite();
            data = value;
        } finally {
            lock.unlock();
        }
    }

    @Override
    public <T extends Source> T getSource(Class<T> sourceClass) throws SQLException {
        lock.lock();
        try {
            String text = value();
            if (text == null) {
                return null;
            }
            return XmlSources.create(connection.xmlFactoryFactory(), text, sourceClass);
        } finally {
            lock.unlock();
        }
    }

    @Override
    public <T extends Result> T setResult(Class<T> resultClass) throws SQLException {
        lock.lock();
        try {
            beginWrite();
            T created = XmlResults.create(connection.xmlFactoryFactory(), resultClass);
            result = created;
            return created;
        } finally {
            lock.unlock();
        }
    }

    // The value for a parameter; a pending stream write is completed first.
    final String text() throws SQLException {
        lock.lock();
        try {
            return value();
        } finally {
            lock.unlock();
        }
    }

    private void beginWrite() throws SQLException {
        checkFreed();
        if (initialized) {
            throw new PSQLException(
                    "This SQLXML value already holds data and cannot be written again.",
                    PSQLState.OBJECT_NOT_IN_STATE);
        }
        initialized = true;
    }

    private String value() throws SQLException {
        checkFreed();
        if (!initialized) {
            throw new PSQLException(
                    "This SQLXML value is empty; write the value before reading it.",
                    PSQLState.OBJECT_NOT_IN_STATE);
        }
        if (binaryWriter != null) {
            data = new String(binaryWriter.toByteArray(), StandardCharsets.UTF_8);
            binaryWriter = null;
        } else if (characterWriter != null) {
            data = characterWriter.toString();
            characterWriter = null;
        } else if (result != null) {
            Result pending = result;
            result = null;                 // pgjdbc clears the result even if the transform fails
            data = XmlResults.text(pending);
        }
        return data;
    }

    private void checkFreed() throws SQLException {
        if (freed) {
            throw new PSQLException("This SQLXML value has been freed.",
                    PSQLState.OBJECT_NOT_IN_STATE);
        }
    }
}