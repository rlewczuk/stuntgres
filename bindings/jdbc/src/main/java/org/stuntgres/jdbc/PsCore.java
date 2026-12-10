package org.stuntgres.jdbc;

import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.OutputStreamWriter;
import java.io.Reader;
import java.io.Writer;
import java.math.BigDecimal;
import java.nio.charset.StandardCharsets;
import java.sql.Array;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.Date;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import java.sql.Types;
import java.util.Arrays;
import java.util.Calendar;
import java.util.List;
import org.stuntgres.core.BasicSetters;
import org.stuntgres.core.ConversionContext;
import org.stuntgres.core.DateTimeSetters;
import org.stuntgres.core.NativeStatement;
import org.stuntgres.core.ObjectSetters;
import org.stuntgres.core.Oid;
import org.stuntgres.core.ParamValue;
import org.stuntgres.core.StreamSetters;
import org.stuntgres.largeobject.LargeObject;
import org.stuntgres.largeobject.LargeObjectManager;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/**
 * Stores prepared SQL and its bindings, converts every setter's value (CORE 9.2; Blob and Clob
 * over large objects, SQLXML) and executes through the statement result chain.
 */
abstract class PsCore extends PgStatement implements PreparedStatement {
    private static final int MAX_PARAMETERS = 65535;
    private static final ParamValue[] NO_PARAMETERS = new ParamValue[0];
    private static final String[] NO_COLUMNS = {};
    private static final int COPY_CHUNK = 8192;

    final String sql;
    final List<NativeStatement> statements;
    // Guarded by connection.lock. A null slot is unset; a ParamValue can carry SQL NULL.
    final ParamValue[] parameters;

    // The connection factory holds connection.lock.
    PsCore(PgConnection connection, String sql, int type, int concurrency,
            int holdability, String[] returningColumns) throws SQLException {
        super(connection, type, concurrency, holdability);
        this.sql = sql;
        // A null column array requests no generated keys, like an empty one.
        statements = parse(sql, true,
                returningColumns == null ? NO_COLUMNS : returningColumns);
        int count = 0;
        for (NativeStatement statement : statements) {
            count += statement.parameterCount();
        }
        if (count > MAX_PARAMETERS) {
            throw new PSQLException(
                    "A statement can have at most 65535 parameters; this one has " + count + ".",
                    PSQLState.INVALID_PARAMETER_VALUE);
        }
        parameters = count == 0 ? NO_PARAMETERS : new ParamValue[count];
        poolable = true;
    }

    final void bind(int parameterIndex, ParamValue value) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (parameterIndex < 1 || parameterIndex > parameters.length) {
                throw Errors.parameterIndex(parameterIndex, parameters.length);
            }
            parameters[parameterIndex - 1] = value;
        } finally {
            connection.lock.unlock();
        }
    }

    final ConversionContext context() {
        return connection.conversionContext();
    }

    // The caller holds connection.lock.
    final void checkParameters() throws SQLException {
        for (int i = 0; i < parameters.length; i++) {
            if (parameters[i] == null) {
                throw new PSQLException("No value specified for parameter " + (i + 1) + ".",
                        PSQLState.INVALID_PARAMETER_VALUE);
            }
        }
    }

    @Override
    public void clearParameters() throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            Arrays.fill(parameters, null);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    int keyCursorType() {
        return ResultSet.TYPE_SCROLL_INSENSITIVE;
    }

    // The caller holds connection.lock.
    private void runPrepared() throws SQLException {
        checkOpen();
        retireKeys();
        checkParameters();
        runParsed(statements, parameters);
    }

    @Override
    public boolean execute() throws SQLException {
        connection.lock.lock();
        try {
            runPrepared();
            return !results.isEmpty() && results.get(0).rows != null;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public ResultSet executeQuery() throws SQLException {
        connection.lock.lock();
        try {
            runPrepared();
            if (results.isEmpty() || results.get(0).rows == null) {
                throw new PSQLException("No results were returned by the query.",
                        PSQLState.NO_DATA);
            }
            if (results.size() > 1) {
                throw new PSQLException("Multiple ResultSets were returned by the query.",
                        PSQLState.TOO_MANY_RESULTS);
            }
            return resultSet(0);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public int executeUpdate() throws SQLException {
        long count = runUpdate();
        return count > Integer.MAX_VALUE ? SUCCESS_NO_INFO : (int) count;
    }

    @Override
    public long executeLargeUpdate() throws SQLException {
        return runUpdate();
    }

    private long runUpdate() throws SQLException {
        connection.lock.lock();
        try {
            runPrepared();
            int size = results.size();
            for (int i = 0; i < size; i++) {
                if (results.get(i).rows != null) {
                    throw new PSQLException("A result was returned when none was expected.",
                            PSQLState.TOO_MANY_RESULTS);
                }
            }
            return size == 0 ? 0 : results.get(0).count;
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public String toString() {
        return sql;
    }

    private static PSQLException refusesSqlText() {
        return new PSQLException(
                "A PreparedStatement cannot execute a statement text given to the method.",
                PSQLState.WRONG_OBJECT_TYPE);
    }

    @Override
    public boolean execute(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public ResultSet executeQuery(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public boolean execute(String sql, int autoGeneratedKeys) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public boolean execute(String sql, int[] columnIndexes) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public boolean execute(String sql, String[] columnNames) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql, int autoGeneratedKeys) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql, int[] columnIndexes) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public int executeUpdate(String sql, String[] columnNames) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql, int autoGeneratedKeys) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql, int[] columnIndexes) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public long executeLargeUpdate(String sql, String[] columnNames) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public void addBatch(String sql) throws SQLException {
        throw refusesSqlText();
    }

    @Override
    public void setNull(int parameterIndex, int sqlType) throws SQLException {
        bind(parameterIndex, BasicSetters.setNull(sqlType, context()));
    }

    @Override
    public void setNull(int parameterIndex, int sqlType, String typeName) throws SQLException {
        bind(parameterIndex, BasicSetters.setNull(sqlType, typeName, context()));
    }

    @Override
    public void setBoolean(int parameterIndex, boolean x) throws SQLException {
        bind(parameterIndex, BasicSetters.setBoolean(x));
    }

    @Override
    public void setByte(int parameterIndex, byte x) throws SQLException {
        bind(parameterIndex, BasicSetters.setShort(x));
    }

    @Override
    public void setShort(int parameterIndex, short x) throws SQLException {
        bind(parameterIndex, BasicSetters.setShort(x));
    }

    @Override
    public void setInt(int parameterIndex, int x) throws SQLException {
        bind(parameterIndex, BasicSetters.setInt(x));
    }

    @Override
    public void setLong(int parameterIndex, long x) throws SQLException {
        bind(parameterIndex, BasicSetters.setLong(x));
    }

    @Override
    public void setFloat(int parameterIndex, float x) throws SQLException {
        bind(parameterIndex, BasicSetters.setFloat(x));
    }

    @Override
    public void setDouble(int parameterIndex, double x) throws SQLException {
        bind(parameterIndex, BasicSetters.setDouble(x));
    }

    @Override
    public void setBigDecimal(int parameterIndex, BigDecimal x) throws SQLException {
        bind(parameterIndex, BasicSetters.setBigDecimal(x));
    }

    @Override
    public void setString(int parameterIndex, String x) throws SQLException {
        bind(parameterIndex, BasicSetters.setString(x, context()));
    }

    @Override
    public void setBytes(int parameterIndex, byte[] x) throws SQLException {
        bind(parameterIndex, BasicSetters.setBytes(x));
    }

    @Override
    public void setDate(int parameterIndex, Date x) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setDate(x, null, context()));
    }

    @Override
    public void setDate(int parameterIndex, Date x, Calendar cal) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setDate(x, cal, context()));
    }

    @Override
    public void setTime(int parameterIndex, Time x) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTime(x, null, context()));
    }

    @Override
    public void setTime(int parameterIndex, Time x, Calendar cal) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTime(x, cal, context()));
    }

    @Override
    public void setTimestamp(int parameterIndex, Timestamp x) throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTimestamp(x, null, context()));
    }

    @Override
    public void setTimestamp(int parameterIndex, Timestamp x, Calendar cal)
            throws SQLException {
        bind(parameterIndex, DateTimeSetters.setTimestamp(x, cal, context()));
    }

    @Override
    public void setAsciiStream(int parameterIndex, InputStream x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setAsciiStream(x, length, context()));
    }

    @Override
    @Deprecated
    public void setUnicodeStream(int parameterIndex, InputStream x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setUnicodeStream(x, length, context()));
    }

    @Override
    public void setBinaryStream(int parameterIndex, InputStream x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setBinaryStream(x, length < 0 ? -2 : length));
    }

    @Override
    public void setBinaryStream(int parameterIndex, InputStream x, long length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setBinaryStream(x, length < 0 ? -2 : length));
    }

    @Override
    public void setBinaryStream(int parameterIndex, InputStream x) throws SQLException {
        bind(parameterIndex, StreamSetters.setBinaryStream(x, -1));
    }

    @Override
    public void setCharacterStream(int parameterIndex, Reader x, int length)
            throws SQLException {
        bind(parameterIndex, StreamSetters.setCharacterStream(x, length, context()));
    }

    @Override
    public void setCharacterStream(int parameterIndex, Reader x) throws SQLException {
        bind(parameterIndex, StreamSetters.setCharacterStream(x, context()));
    }

    @Override
    public void setObject(int parameterIndex, Object x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x instanceof PgSQLXML xml) {
                bind(parameterIndex, sqlXml(xml));
            } else if (x instanceof Blob) {
                setBlob(parameterIndex, (Blob) x);
            } else if (x instanceof Clob) {
                setClob(parameterIndex, (Clob) x);
            } else {
                bind(parameterIndex, ObjectSetters.setObject(x, context()));
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType) throws SQLException {
        setObject(parameterIndex, x, targetSqlType, -1);
    }

    @Override
    public void setObject(int parameterIndex, Object x, int targetSqlType, int scale)
            throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x instanceof PgSQLXML xml) {
                bind(parameterIndex, sqlXml(xml));
            } else if (x instanceof Blob) {
                setBlob(parameterIndex, (Blob) x);
            } else if (x instanceof Clob) {
                setClob(parameterIndex, (Clob) x);
            } else if (x instanceof InputStream && targetSqlType == Types.BLOB) {
                setBlob(parameterIndex, (InputStream) x);
            } else {
                bind(parameterIndex, ObjectSetters.setObject(x, targetSqlType, scale, context()));
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setArray(int parameterIndex, Array x) throws SQLException {
        bind(parameterIndex, x == null ? BasicSetters.setNull(Types.ARRAY, context())
                : ObjectSetters.setObject(x, context()));
    }

    @Override
    public void setBlob(int parameterIndex, Blob x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.BLOB, context()));
                return;
            }
            long length = x.length();
            if (length < 0) {
                length = Long.MAX_VALUE;
            }
            try (InputStream in = x.getBinaryStream()) {
                bind(parameterIndex, BasicSetters.setLong(createBlob(in, length)));
            } catch (IOException failure) {
                throw new PSQLException("Unexpected error writing large object to database.",
                        PSQLState.UNEXPECTED_ERROR, failure);
            }
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setBlob(int parameterIndex, InputStream x, long length) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.BLOB, context()));
                return;
            }
            if (length < 0) {
                throw new PSQLException("Invalid stream length " + length + ".",
                        PSQLState.INVALID_PARAMETER_VALUE);
            }
            bind(parameterIndex, BasicSetters.setLong(createBlob(x, length)));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setBlob(int parameterIndex, InputStream x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.BLOB, context()));
                return;
            }
            bind(parameterIndex, BasicSetters.setLong(createBlob(x, Long.MAX_VALUE)));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public void setClob(int parameterIndex, Clob x) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (x == null) {
                bind(parameterIndex, BasicSetters.setNull(Types.CLOB, context()));
                return;
            }
            bind(parameterIndex, BasicSetters.setLong(createClob(x.getCharacterStream())));
        } finally {
            connection.lock.unlock();
        }
    }

    private long createBlob(InputStream in, long length) throws SQLException {
        LargeObjectManager manager = connection.getLargeObjectAPI();
        long oid = manager.createLO();
        try (LargeObject object = manager.open(oid);
                OutputStream out = object.getOutputStream()) {
            byte[] buffer = new byte[(int) Math.min(length, COPY_CHUNK)];
            while (length > 0) {
                int count = in.read(buffer, 0, (int) Math.min(buffer.length, length));
                if (count < 0) {
                    break;
                }
                out.write(buffer, 0, count);
                length -= count;
            }
        } catch (IOException failure) {
            throw new PSQLException("Unexpected error writing large object to database.",
                    PSQLState.UNEXPECTED_ERROR, failure);
        }
        return oid;
    }

    private long createClob(Reader reader) throws SQLException {
        LargeObjectManager manager = connection.getLargeObjectAPI();
        long oid = manager.createLO();
        try (LargeObject object = manager.open(oid);
                Writer out = new OutputStreamWriter(object.getOutputStream(),
                        StandardCharsets.UTF_8)) {
            reader.transferTo(out);
        } catch (IOException failure) {
            throw new PSQLException("Unexpected error writing large object to database.",
                    PSQLState.UNEXPECTED_ERROR, failure);
        }
        return oid;
    }

    @Override
    public void setSQLXML(int parameterIndex, SQLXML xmlObject) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            bind(parameterIndex, sqlXml(xmlObject));
        } finally {
            connection.lock.unlock();
        }
    }

    // The caller holds connection.lock.
    private ParamValue sqlXml(SQLXML xmlObject) throws SQLException {
        if (xmlObject == null) {
            return BasicSetters.setNull(Types.SQLXML, context());
        }
        String text = xmlObject instanceof PgSQLXML xml ? xml.text() : xmlObject.getString();
        if (text == null) {
            return BasicSetters.setNull(Types.SQLXML, context());
        }
        return new ParamValue(Oid.XML, text);
    }
}
