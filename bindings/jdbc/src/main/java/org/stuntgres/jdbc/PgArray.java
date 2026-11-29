package org.stuntgres.jdbc;

import java.sql.Array;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.SQLFeatureNotSupportedException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.locks.ReentrantLock;
import org.stuntgres.core.ArrayFormat;
import org.stuntgres.core.ArrayText;
import org.stuntgres.core.ObjectGetters;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeTable;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** A JDBC array backed by PostgreSQL array text. */
public class PgArray implements Array {
    private final ReentrantLock lock;
    private final int oid;
    // The lock remains the array's guard after free detaches the connection and text.
    private PgConnection connection;
    private String text;

    /** Creates an array for the given connection, array type OID and nullable text. */
    public PgArray(PgConnection connection, int oid, String text) {
        this.lock = connection.lock;
        this.connection = connection;
        this.oid = oid;
        this.text = text;
    }

    @Override
    public String getBaseTypeName() throws SQLException {
        lock.lock();
        try {
            return elementType(columnType()).name();
        } finally {
            lock.unlock();
        }
    }

    @Override
    public int getBaseType() throws SQLException {
        lock.lock();
        try {
            return elementType(columnType()).sqlType();
        } finally {
            lock.unlock();
        }
    }

    @Override
    public Object getArray() throws SQLException {
        return arrayValue(1, 0, null);
    }

    @Override
    public Object getArray(Map<String, Class<?>> map) throws SQLException {
        return arrayValue(1, 0, map);
    }

    @Override
    public Object getArray(long index, int count) throws SQLException {
        return arrayValue(index, count, null);
    }

    @Override
    public Object getArray(long index, int count, Map<String, Class<?>> map) throws SQLException {
        return arrayValue(index, count, map);
    }

    private Object arrayValue(long index, int count, Map<String, Class<?>> map)
            throws SQLException {
        checkMap(map);
        lock.lock();
        try {
            if (text == null) {
                checkLowerBound(index, 0);
                return null;
            }
            PgType type = columnType();
            if (!type.isArray()) {
                checkLowerBound(index, 0);
                PgType element = elementType(type);
                Object[] values = ArrayText.splitElements(text, type.delimiter());
                count = sliceCount(index, count, values.length, false);
                if (index != 1 || count != values.length) {
                    int start = (int) (index - 1);
                    values = Arrays.copyOfRange(values, start, start + count);
                }
                return ObjectGetters.getArray(values, element, connection.conversionContext());
            }
            String selected = text;
            if (index != 1 || count != 0) {
                char delimiter = type.delimiter();
                Object[] values = ArrayText.parse(text, delimiter);
                count = sliceCount(index, count, values.length, false);
                if (count != values.length) {
                    int start = (int) (index - 1);
                    // Conversion accepts text; only the requested elements may be converted.
                    selected = ArrayFormat.format(Arrays.copyOfRange(values, start, start + count),
                            delimiter);
                }
            }
            return ObjectGetters.getArray(selected, elementType(type),
                    connection.conversionContext());
        } finally {
            lock.unlock();
        }
    }

    @Override
    public ResultSet getResultSet() throws SQLException {
        return arrayRows(1, 0, null);
    }

    @Override
    public ResultSet getResultSet(Map<String, Class<?>> map) throws SQLException {
        return arrayRows(1, 0, map);
    }

    @Override
    public ResultSet getResultSet(long index, int count) throws SQLException {
        return arrayRows(index, count, null);
    }

    @Override
    public ResultSet getResultSet(long index, int count, Map<String, Class<?>> map)
            throws SQLException {
        return arrayRows(index, count, map);
    }

    private ResultSet arrayRows(long index, int count, Map<String, Class<?>> map)
            throws SQLException {
        checkMap(map);
        lock.lock();
        try {
            if (text == null) {
                checkLowerBound(index, 0);
            }
            PgType type = arrayType();
            char delimiter = type.delimiter();
            Object[] values = ArrayText.parse(Objects.requireNonNull(text), delimiter);
            count = sliceCount(index, count, values.length, true);
            int start = (int) (index - 1);
            boolean nested = ArrayText.dimensions(values) > 1;
            List<String[]> rows = new ArrayList<>(count);
            for (int i = start; i < start + count; i++) {
                Object value = values[i];
                String cell = value instanceof Object[] ? ArrayFormat.format(value, delimiter)
                        : (String) value;
                rows.add(new String[] {Integer.toString(i + 1), cell});
            }
            MemoryResultData data = new MemoryResultData(new String[] {"INDEX", "VALUE"},
                    new int[] {Oid.INT4, nested ? oid : type.elementOid()}, rows);
            return new PgResultSet(null, connection, data, ResultSet.TYPE_SCROLL_INSENSITIVE,
                    ResultSet.CONCUR_READ_ONLY, ResultSet.CLOSE_CURSORS_AT_COMMIT, 0, 0);
        } finally {
            lock.unlock();
        }
    }

    private static void checkMap(Map<String, Class<?>> map) throws SQLException {
        if (map != null && !map.isEmpty()) {
            throw new SQLFeatureNotSupportedException("Custom type maps are not supported.",
                    PSQLState.NOT_IMPLEMENTED.getState());
        }
    }

    private static void checkLowerBound(long index, int length) throws SQLException {
        if (index < 1) {
            throw outOfRange(index, length);
        }
    }

    private static int sliceCount(long index, int count, int length, boolean rows)
            throws SQLException {
        checkLowerBound(index, length);
        if (count == 0) {
            count = length;
        }
        long start = index - 1;
        if (count < 0 || start > (long) length - count) {
            // The Array and ResultSet paths report one-based and zero-based end respectively.
            long first = rows ? start : index;
            long end = count > 0 && first > Long.MAX_VALUE - count ? first : first + count;
            throw outOfRange(end, length);
        }
        return count;
    }

    private static PSQLException outOfRange(long position, int length) {
        return new PSQLException("The array index is out of range: " + position
                + ", number of elements: " + length + ".", PSQLState.DATA_ERROR);
    }

    // The caller holds lock.
    private PgType columnType() throws SQLException {
        PgType type = TypeTable.find(oid, connection.typeLookup());
        if (type == null) {
            throw missingElementType();
        }
        return type;
    }

    // The caller holds lock.
    private PgType arrayType() throws SQLException {
        PgType type = columnType();
        if (!type.isArray()) {
            throw missingElementType();
        }
        return type;
    }

    // The caller holds lock. Resolve the typelem/element link; a type without one is the
    // 02000 case.
    private PgType elementType(PgType type) throws SQLException {
        PgType element = connection.typeLookup().elementOf(type);
        if (element == null) {
            throw missingElementType();
        }
        return element;
    }

    private PSQLException missingElementType() {
        return new PSQLException("No array element type was found for OID "
                + Integer.toUnsignedString(oid) + ".", PSQLState.NO_DATA);
    }

    @Override
    public void free() {
        lock.lock();
        try {
            connection = null;
            text = null;
        } finally {
            lock.unlock();
        }
    }

    /** Returns the array text as supplied, or null for a null or freed array. */
    @Override
    public String toString() {
        lock.lock();
        try {
            return text;
        } finally {
            lock.unlock();
        }
    }
}
