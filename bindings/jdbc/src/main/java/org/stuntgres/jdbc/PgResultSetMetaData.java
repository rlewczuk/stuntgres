package org.stuntgres.jdbc;

import java.sql.ResultSetMetaData;
import java.sql.SQLException;
import org.stuntgres.PGResultSetMetaData;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeTable;

/**
 * Stuntgres implementation of JDBC result-set metadata: answers from detached descriptors and
 * the shared type table, and result-column provenance through the connection's table-wide
 * catalog cache.
 */
public final class PgResultSetMetaData implements ResultSetMetaData, PGResultSetMetaData {
    private static final String TABLE_COLUMNS = """
            SELECT a.attnum, a.attname, c.relname, n.nspname,
                   (a.attnotnull OR (t.typtype = 'd' AND t.typnotnull)) AS notnull,
                   (a.attidentity <> '' OR COALESCE(\
            pg_catalog.pg_get_expr(d.adbin, d.adrelid), '') LIKE '%nextval(%') AS autoinc
              FROM pg_catalog.pg_class c
              JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
              JOIN pg_catalog.pg_attribute a ON a.attrelid = c.oid
              JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
              LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
             WHERE c.oid = $1 AND a.attnum > 0 AND NOT a.attisdropped
             ORDER BY a.attnum
            """;
    private static final ColumnInfo NO_COLUMN = new ColumnInfo("", "", "",
            columnNullableUnknown, false);

    private final PgConnection connection;
    private final ResultData data;

    PgResultSetMetaData(PgConnection connection, ResultData data) {
        this.connection = connection;
        this.data = data;
    }

    @Override
    public int getColumnCount() throws SQLException {
        return data.columnCount();
    }

    @Override
    public String getColumnLabel(int column) throws SQLException {
        return data.name(columnOffset(column));
    }

    @Override
    public String getColumnName(int column) throws SQLException {
        return data.name(columnOffset(column));
    }

    @Override
    public int getColumnType(int column) throws SQLException {
        return columnType(column).sqlType();
    }

    @Override
    public String getColumnClassName(int column) throws SQLException {
        return columnType(column).className();
    }

    @Override
    public int getPrecision(int column) throws SQLException {
        int offset = columnOffset(column);
        return TypeTable.precision(data.typeOid(offset), data.typeModifier(offset));
    }

    @Override
    public int getScale(int column) throws SQLException {
        int offset = columnOffset(column);
        return TypeTable.scale(data.typeOid(offset), data.typeModifier(offset));
    }

    @Override
    public int getColumnDisplaySize(int column) throws SQLException {
        int offset = columnOffset(column);
        return TypeTable.displaySize(data.typeOid(offset), data.typeModifier(offset));
    }

    @Override
    public boolean isSigned(int column) throws SQLException {
        return TypeTable.isSigned(data.typeOid(columnOffset(column)));
    }

    @Override
    public boolean isCaseSensitive(int column) throws SQLException {
        return TypeTable.isCaseSensitive(data.typeOid(columnOffset(column)));
    }

    @Override
    public boolean isCurrency(int column) throws SQLException {
        return data.typeOid(columnOffset(column)) == Oid.MONEY;
    }

    @Override
    public boolean isSearchable(int column) throws SQLException {
        columnOffset(column);
        return true;
    }

    @Override
    public boolean isReadOnly(int column) throws SQLException {
        columnOffset(column);
        return false;
    }

    @Override
    public boolean isWritable(int column) throws SQLException {
        columnOffset(column);
        return true;
    }

    @Override
    public boolean isDefinitelyWritable(int column) throws SQLException {
        columnOffset(column);
        return false;
    }

    @Override
    public String getCatalogName(int column) throws SQLException {
        columnOffset(column);
        return "";
    }

    @Override
    public String getSchemaName(int column) throws SQLException {
        columnOffset(column);
        return "";
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        if (iface.isInstance(this)) {
            return iface.cast(this);
        }
        throw Errors.cannotUnwrap(iface);
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) throws SQLException {
        return iface.isInstance(this);
    }

    /** {@inheritDoc} */
    @Override
    public String getBaseColumnName(int column) throws SQLException {
        return origin(columnOffset(column)).column;
    }

    /** {@inheritDoc} */
    @Override
    public String getBaseTableName(int column) throws SQLException {
        return origin(columnOffset(column)).table;
    }

    /** {@inheritDoc} */
    @Override
    public String getBaseSchemaName(int column) throws SQLException {
        return origin(columnOffset(column)).schema;
    }

    /** {@inheritDoc} */
    @Override
    public int getFormat(int column) throws SQLException {
        columnOffset(column);
        return 0;
    }

    @Override
    public String getTableName(int column) throws SQLException {
        return getBaseTableName(column);
    }

    @Override
    public int isNullable(int column) throws SQLException {
        return origin(columnOffset(column)).nullable;
    }

    @Override
    public boolean isAutoIncrement(int column) throws SQLException {
        return origin(columnOffset(column)).autoIncrement;
    }

    @Override
    public String getColumnTypeName(int column) throws SQLException {
        int offset = columnOffset(column);
        String serial = switch (data.typeOid(offset)) {
            case Oid.INT2 -> "smallserial";
            case Oid.INT4 -> "serial";
            case Oid.INT8 -> "bigserial";
            default -> null;
        };
        return serial != null && origin(offset).autoIncrement
                ? serial : columnType(column).name();
    }

    private int columnOffset(int column) throws SQLException {
        int count = data.columnCount();
        if (column < 1 || column > count) {
            throw Errors.columnIndex(column, count);
        }
        return column - 1;
    }

    private PgType columnType(int column) throws SQLException {
        int oid = data.typeOid(columnOffset(column));
        // TypeTable may reach the connection's mutable catalog cache on a miss.
        connection.lock.lock();
        try {
            return TypeTable.find(oid, connection.typeLookup());
        } finally {
            connection.lock.unlock();
        }
    }

    private ColumnInfo origin(int offset) throws SQLException {
        int table = data.tableOid(offset);
        if (table == 0) {
            return NO_COLUMN;
        }
        int attribute = data.tableColumn(offset);
        if (attribute <= 0) {
            return NO_COLUMN;
        }
        Long key = columnKey(table, attribute);
        connection.lock.lock();
        try {
            ColumnInfo cached = connection.columnInfo.get(key);
            if (cached != null) {
                return cached;
            }

            // Attribute zero marks a completed table load, even if no columns were returned.
            Long completionKey = columnKey(table, 0);
            if (connection.columnInfo.containsKey(completionKey)) {
                return NO_COLUMN;
            }
            loadTable(table);
            connection.columnInfo.put(completionKey, NO_COLUMN);
            return connection.columnInfo.getOrDefault(key, NO_COLUMN);
        } finally {
            connection.lock.unlock();
        }
    }

    // The connection lock is held throughout the lookup and cache population.
    private void loadTable(int table) throws SQLException {
        var rows = connection.queryOwn(TABLE_COLUMNS, Integer.toUnsignedString(table));
        for (int row = 0; row < rows.rowCount(); row++) {
            int attribute = Integer.parseInt(rows.string(row, 0));
            int nullable = "t".equals(rows.string(row, 4)) ? columnNoNulls : columnNullable;
            boolean autoIncrement = "t".equals(rows.string(row, 5));
            connection.columnInfo.putIfAbsent(columnKey(table, attribute),
                    new ColumnInfo(rows.string(row, 3), rows.string(row, 2), rows.string(row, 1),
                            nullable, autoIncrement));
        }
    }

    private static long columnKey(int table, int attribute) {
        return (Integer.toUnsignedLong(table) << 16) | attribute;
    }
}
