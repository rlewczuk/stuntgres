package org.stuntgres.jdbc;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.net.InetAddress;
import java.sql.Array;
import java.sql.Blob;
import java.sql.Clob;
import java.sql.Date;
import java.sql.NClob;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import java.sql.Types;
import java.time.LocalDate;
import java.time.LocalDateTime;
import java.time.LocalTime;
import java.time.OffsetDateTime;
import java.time.OffsetTime;
import java.util.Calendar;
import java.util.Map;
import java.util.UUID;
import org.stuntgres.PGRefCursorResultSet;
import org.stuntgres.core.ClassGetters;
import org.stuntgres.core.NumberText;
import org.stuntgres.core.ObjectGetters;
import org.stuntgres.core.PgType;
import org.stuntgres.pq.PqResult;
import org.stuntgres.util.PGobject;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Object, array, LOB, SQLXML and ref-cursor views of a result cell. */
abstract class RsObjectGetters extends RsDateTimeGetters implements PGRefCursorResultSet {
    // Set only on the result set a FETCH created; guarded by connection.lock.
    String refCursorName;

    RsObjectGetters(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }

    @Override
    public Object getObject(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            return readObject(columnIndex);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Object getObject(String columnLabel) throws SQLException {
        return getObject(findColumn(columnLabel));
    }

    @Override
    public Object getObject(int columnIndex, Map<String, Class<?>> map) throws SQLException {
        connection.lock.lock();
        try {
            checkOpen();
            if (map != null && !map.isEmpty()) {
                throw new SQLFeatureNotSupportedException("Custom type maps are not supported.",
                        PSQLState.NOT_IMPLEMENTED.getState());
            }
            return readObject(columnIndex);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Object getObject(String columnLabel, Map<String, Class<?>> map) throws SQLException {
        return getObject(findColumn(columnLabel), map);
    }

    @Override
    public <T> T getObject(int columnIndex, Class<T> type) throws SQLException {
        connection.lock.lock();
        try {
            if (type == null) {
                throw Errors.invalidValue("type", null);
            }
            String value = text(columnIndex);
            if (type == Blob.class || type == Clob.class
                    || type == NClob.class || type == SQLXML.class) {
                return readLobOrXml(columnIndex, type);
            }
            if (value == null && acceptsAnyNull(type)) {
                return null;
            }

            PgType column = columnType(columnIndex);
            int sqlType = column.sqlType();
            if (type == UUID.class) {
                // pgjdbc answers UUID with cast(getObject(i)): the default object of 10.4,
                // whose failure (for example a ref-cursor fetch, 34000) propagates.
                Object object = readObject(columnIndex);
                checkAdmission(object instanceof UUID, column, type);
                return type.cast(object);
            }
            if (type == Array.class) {
                checkAdmission(sqlType == Types.ARRAY, column, type);
                return value == null ? null : type.cast(array(columnIndex, value));
            }
            return value == null ? typedNull(column, type)
                    : ClassGetters.getObject(value, column, type, context());
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public <T> T getObject(String columnLabel, Class<T> type) throws SQLException {
        return getObject(findColumn(columnLabel), type);
    }

    @Override
    public Array getArray(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null : array(columnIndex, value);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Array getArray(String columnLabel) throws SQLException {
        return getArray(findColumn(columnLabel));
    }

    @Override
    public Blob getBlob(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            if (text(columnIndex) == null) {
                return null;
            }
            return new PgBlob(connection, getLong(columnIndex));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Blob getBlob(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getBlob(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Clob getClob(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            if (text(columnIndex) == null) {
                return null;
            }
            return new PgClob(connection, getLong(columnIndex));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public Clob getClob(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getClob(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public SQLXML getSQLXML(int columnIndex) throws SQLException {
        connection.lock.lock();
        try {
            String value = text(columnIndex);
            return value == null ? null : new PgSQLXML(connection, value);
        } finally {
            connection.lock.unlock();
        }
    }

    @Override
    public SQLXML getSQLXML(String columnLabel) throws SQLException {
        connection.lock.lock();
        try {
            return getSQLXML(findColumn(columnLabel));
        } finally {
            connection.lock.unlock();
        }
    }

    /**
     * Returns the name of the cursor this result set was fetched from.
     *
     * @return the cursor name, or null when this result set was not fetched from a cursor
     * @deprecated read the {@code refcursor} column with getString instead
     */
    @Override
    @Deprecated
    public String getRefCursor() {
        connection.lock.lock();
        try {
            return refCursorName;
        } finally {
            connection.lock.unlock();
        }
    }

    private <T> T readLobOrXml(int columnIndex, Class<T> type) throws SQLException {
        PgType column = pgType(columnIndex);
        String name = column == null ? "unknown" : column.name();
        int sqlType = column == null ? Types.OTHER : column.sqlType();
        boolean admitted;
        if (type == Blob.class) {
            admitted = sqlType == Types.BLOB || sqlType == Types.BINARY
                    || sqlType == Types.BIGINT;
        } else if (type == Clob.class) {
            admitted = sqlType == Types.CLOB || sqlType == Types.BIGINT;
        } else if (type == SQLXML.class) {
            admitted = sqlType == Types.SQLXML;
        } else {
            admitted = false;
        }
        if (!admitted) {
            throw new PSQLException("A column of type " + name + " cannot be read as "
                    + type.getName() + ".", PSQLState.INVALID_PARAMETER_VALUE);
        }
        if (type == Blob.class) {
            return type.cast(getBlob(columnIndex));
        }
        if (type == Clob.class) {
            return type.cast(getClob(columnIndex));
        }
        return type.cast(getSQLXML(columnIndex));
    }

    private PgResultSet readRefCursor(String name) throws SQLException {
        String quoted = connection.escapeIdentifier(name);
        PqResult fetched = connection.execOwn("FETCH ALL IN " + quoted);
        PgResultSet rows = new PgResultSet(null, connection, new PqResultData(fetched),
                ResultSet.TYPE_SCROLL_INSENSITIVE, ResultSet.CONCUR_READ_ONLY,
                connection.getHoldability(), 0, 0);
        rows.refCursorName = name;
        connection.execOwn("CLOSE " + quoted);
        return rows;
    }

    private Object readObject(int columnIndex) throws SQLException {
        String value = text(columnIndex);
        if (value == null) {
            return null;
        }
        PgType column = columnType(columnIndex);
        int sqlType = column.sqlType();
        if (sqlType == Types.ARRAY) {
            return array(columnIndex, value);
        }
        Class<? extends PGobject> custom = connection.customTypes.get(column.pgObjectName());
        if (custom != null) {
            return customObject(custom, column.pgObjectName(), value);
        }
        if (sqlType == Types.SQLXML) {
            return getSQLXML(columnIndex);
        }
        if (sqlType == Types.REF_CURSOR) {
            return readRefCursor(value);
        }
        Object converted = ObjectGetters.getObject(value, column, typmod(columnIndex), context());
        if (converted instanceof String string) {
            return trim(columnIndex, string);
        }
        if (converted instanceof byte[] bytes) {
            return trim(columnIndex, bytes);
        }
        return converted;
    }

    private PgType columnType(int columnIndex) throws SQLException {
        PgType column = pgType(columnIndex);
        if (column == null) {
            throw new PSQLException("No column type was found for OID "
                    + Integer.toUnsignedString(oid(columnIndex)) + ".", PSQLState.NO_DATA);
        }
        return column;
    }

    private Array array(int columnIndex, String value) {
        return connection.makeArray(oid(columnIndex), NumberText.withoutCurrency(value));
    }

    private static PGobject customObject(Class<? extends PGobject> type, String name, String value)
            throws SQLException {
        PGobject object;
        try {
            object = type.getDeclaredConstructor().newInstance();
        } catch (ReflectiveOperationException failure) {
            throw new PSQLException("Cannot create an object for the type " + name + ".",
                    PSQLState.CONNECTION_FAILURE, failure);
        }
        object.setType(name);
        object.setValue(value);
        return object;
    }

    private static boolean acceptsAnyNull(Class<?> type) {
        return type == UUID.class || type == InetAddress.class || type == LocalDate.class
                || type == LocalTime.class || type == LocalDateTime.class
                || type == OffsetDateTime.class || type == OffsetTime.class;
    }

    private static <T> T typedNull(PgType column, Class<T> type) throws SQLException {
        if (PGobject.class.isAssignableFrom(type)) {
            PGobject object = ObjectGetters.pgObject(column.pgObjectName(), null);
            checkAdmission(type.isInstance(object), column, type);
            return type.cast(object);
        }
        boolean accepted = switch (column.sqlType()) {
            case Types.CHAR, Types.VARCHAR -> type == String.class;
            case Types.NUMERIC, Types.DECIMAL -> type == BigDecimal.class;
            case Types.BOOLEAN, Types.BIT -> type == Boolean.class;
            case Types.SMALLINT -> type == Short.class || type == Integer.class;
            case Types.INTEGER -> type == Integer.class;
            case Types.BIGINT -> type == Long.class || type == BigInteger.class;
            case Types.REAL -> type == Float.class;
            case Types.FLOAT, Types.DOUBLE -> type == Double.class;
            case Types.DATE -> type == Date.class;
            case Types.TIME -> type == Time.class;
            case Types.TIMESTAMP -> type == Timestamp.class || type == Calendar.class
                    || type == java.util.Date.class;
            case Types.TIMESTAMP_WITH_TIMEZONE -> type == Timestamp.class || type == Calendar.class;
            case Types.BINARY, Types.VARBINARY, Types.LONGVARBINARY -> type == byte[].class;
            default -> false;
        };
        checkAdmission(accepted, column, type);
        return null;
    }

    private static void checkAdmission(boolean accepted, PgType column, Class<?> type)
            throws SQLException {
        if (!accepted) {
            throw new PSQLException("A column of type " + column.name() + " cannot be read as "
                    + type.getName() + ".", PSQLState.INVALID_PARAMETER_VALUE);
        }
    }
}
