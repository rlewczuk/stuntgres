package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.io.InputStream;
import java.io.Reader;
import java.lang.reflect.Array;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.math.BigDecimal;
import java.net.URL;
import java.sql.Blob;
import java.sql.CallableStatement;
import java.sql.Clob;
import java.sql.Connection;
import java.sql.Date;
import java.sql.JDBCType;
import java.sql.NClob;
import java.sql.RowId;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.sql.SQLType;
import java.sql.SQLXML;
import java.sql.Time;
import java.sql.Timestamp;
import java.sql.Types;
import java.util.Arrays;
import java.util.Calendar;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.function.Executable;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.ReferenceToo;
import org.stuntgres.testing.TestDatabase;

@DatabaseTest
@ReferenceToo
@Modes({Mode.REFERENCE, Mode.ORACLE, Mode.SERVER})
class CallRejectedTest {
    private static final String[] REJECTED = {
        "getRef(int)", "getBlob(int)", "getClob(int)",
        "registerOutParameter(int, int, String)",
        "registerOutParameter(String, int)", "registerOutParameter(String, int, int)",
        "registerOutParameter(String, int, String)",
        "getURL(int)", "setURL(String, URL)", "setNull(String, int)",
        "setBoolean(String, boolean)", "setByte(String, byte)", "setShort(String, short)",
        "setInt(String, int)", "setLong(String, long)", "setFloat(String, float)",
        "setDouble(String, double)", "setBigDecimal(String, BigDecimal)",
        "setString(String, String)", "setBytes(String, byte[])", "setDate(String, Date)",
        "setTime(String, Time)", "setTimestamp(String, Timestamp)",
        "setAsciiStream(String, InputStream, int)",
        "setBinaryStream(String, InputStream, int)",
        "setObject(String, Object, int, int)", "setObject(String, Object, int)",
        "setObject(String, Object)", "setCharacterStream(String, Reader, int)",
        "setDate(String, Date, Calendar)", "setTime(String, Time, Calendar)",
        "setTimestamp(String, Timestamp, Calendar)", "setNull(String, int, String)",
        "getString(String)", "getBoolean(String)", "getByte(String)", "getShort(String)",
        "getInt(String)", "getLong(String)", "getFloat(String)", "getDouble(String)",
        "getBytes(String)", "getDate(String)", "getTime(String)", "getTimestamp(String)",
        "getObject(String)", "getBigDecimal(String)", "getObject(String, Map)",
        "getRef(String)", "getBlob(String)", "getClob(String)", "getArray(String)",
        "getDate(String, Calendar)", "getTime(String, Calendar)",
        "getTimestamp(String, Calendar)", "getURL(String)", "getRowId(int)",
        "getRowId(String)", "setRowId(String, RowId)", "setNString(String, String)",
        "setNCharacterStream(String, Reader, long)", "setNClob(String, NClob)",
        "setClob(String, Reader, long)", "setBlob(String, InputStream, long)",
        "setNClob(String, Reader, long)", "getNClob(int)", "getNClob(String)",
        "setSQLXML(String, SQLXML)", "getSQLXML(String)", "getNString(int)",
        "getNString(String)", "getNCharacterStream(int)", "getNCharacterStream(String)",
        "getCharacterStream(int)", "getCharacterStream(String)", "setBlob(String, Blob)",
        "setClob(String, Clob)", "setAsciiStream(String, InputStream, long)",
        "setBinaryStream(String, InputStream, long)",
        "setCharacterStream(String, Reader, long)",
        "setAsciiStream(String, InputStream)", "setBinaryStream(String, InputStream)",
        "setCharacterStream(String, Reader)", "setNCharacterStream(String, Reader)",
        "setClob(String, Reader)", "setBlob(String, InputStream)", "setNClob(String, Reader)",
        "getObject(String, Class)",
        "setObject(String, Object, SQLType, int)", "setObject(String, Object, SQLType)",
        "registerOutParameter(int, SQLType)", "registerOutParameter(int, SQLType, int)",
        "registerOutParameter(int, SQLType, String)",
        "registerOutParameter(String, SQLType)", "registerOutParameter(String, SQLType, int)",
        "registerOutParameter(String, SQLType, String)",
    };

    private static final Map<String, Class<?>> TYPES = Map.ofEntries(
            Map.entry("int", int.class),
            Map.entry("boolean", boolean.class),
            Map.entry("byte", byte.class),
            Map.entry("short", short.class),
            Map.entry("long", long.class),
            Map.entry("float", float.class),
            Map.entry("double", double.class),
            Map.entry("String", String.class),
            Map.entry("BigDecimal", BigDecimal.class),
            Map.entry("URL", URL.class),
            Map.entry("Date", Date.class),
            Map.entry("Time", Time.class),
            Map.entry("Timestamp", Timestamp.class),
            Map.entry("InputStream", InputStream.class),
            Map.entry("Reader", Reader.class),
            Map.entry("Object", Object.class),
            Map.entry("byte[]", byte[].class),
            Map.entry("Map", Map.class),
            Map.entry("Calendar", Calendar.class),
            Map.entry("RowId", RowId.class),
            Map.entry("NClob", NClob.class),
            Map.entry("SQLXML", SQLXML.class),
            Map.entry("Blob", Blob.class),
            Map.entry("Clob", Clob.class),
            Map.entry("SQLType", SQLType.class),
            Map.entry("Class", Class.class));

    @Test
    void namedParameters(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("{call f()}")) {
            assertRejected(() -> call.setInt("p", 1));
            assertRejected(() -> call.getString("p"));
            assertRejected(() -> call.registerOutParameter("p", Types.INTEGER));
        }
    }

    @Test
    void rejectedIndexForms(TestDatabase db) throws SQLException {
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("{call f()}")) {
            assertRejected(() -> call.getRef(1));
            assertRejected(() -> call.getBlob(1));
            assertRejected(() -> call.getClob(1));
            assertRejected(() -> call.getURL(1));
            assertRejected(() -> call.getRowId(1));
            assertRejected(() -> call.getNClob(1));
            assertRejected(() -> call.getNString(1));
            assertRejected(() -> call.getNCharacterStream(1));
            assertRejected(() -> call.getCharacterStream(1));
            assertRejected(() -> call.registerOutParameter(1, Types.INTEGER, "int4"));
            assertRejected(() -> call.registerOutParameter(1, JDBCType.INTEGER));
            assertRejected(() -> call.registerOutParameter(1, JDBCType.INTEGER, 0));
            assertRejected(() -> call.registerOutParameter(1, JDBCType.INTEGER, "int4"));
        }
    }

    @Test
    void everyRejectedMethod(TestDatabase db) throws SQLException {
        assertEquals(96, REJECTED.length);
        assertEquals(96, Arrays.stream(REJECTED).distinct().count());
        try (Connection connection = db.connect();
                CallableStatement call = connection.prepareCall("{call f()}")) {
            for (String signature : REJECTED) {
                Method method = resolve(signature);
                Object[] args = arguments(method);
                Executable action = () -> {
                    try {
                        method.invoke(call, args);
                    } catch (InvocationTargetException failure) {
                        throw failure.getTargetException();
                    }
                };
                assertRejected(action);
            }
        }
    }

    private static void assertRejected(Executable action) {
        assertSqlState(SQLFeatureNotSupportedException.class, "0A000", action);
    }

    private static Method resolve(String signature) {
        int open = signature.indexOf('(');
        String name = signature.substring(0, open);
        String parameters = signature.substring(open + 1, signature.length() - 1);
        Class<?>[] types = parameters.isEmpty() ? new Class<?>[0]
                : Arrays.stream(parameters.split(","))
                        .map(String::trim)
                        .map(CallRejectedTest::type)
                        .toArray(Class<?>[]::new);
        try {
            return CallableStatement.class.getMethod(name, types);
        } catch (NoSuchMethodException missing) {
            throw new AssertionError("no CallableStatement method " + signature, missing);
        }
    }

    private static Class<?> type(String name) {
        Class<?> type = TYPES.get(name);
        if (type == null) {
            throw new AssertionError("no parameter type " + name);
        }
        return type;
    }

    private static Object[] arguments(Method method) {
        Class<?>[] types = method.getParameterTypes();
        Object[] args = new Object[types.length];
        for (int i = 0; i < types.length; i++) {
            Class<?> type = types[i];
            if (type.isPrimitive()) {
                args[i] = Array.get(Array.newInstance(type, 1), 0);
            } else if (type == byte[].class) {
                args[i] = new byte[0];
            } else if (type == SQLType.class) {
                args[i] = JDBCType.INTEGER;
            }
        }
        return args;
    }
}