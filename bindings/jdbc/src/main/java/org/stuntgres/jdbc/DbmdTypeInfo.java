package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Set;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeLookup;
import org.stuntgres.core.TypeTable;

/**
 * The metadata object's type answers: one row per type of {@code pg_catalog.pg_type} the
 * session may use, with the JDBC type, precision, quoting, nullability, case sensitivity,
 * searchability, signedness, scales and radix PostgreSQL and pgjdbc report, plus the three
 * synthetic serial names. Rows are built in memory; the query runs under the connection
 * lock.
 */
final class DbmdTypeInfo {
    private static final String TYPES_SQL =
            "SELECT t.typname, t.oid"
            + " FROM pg_catalog.pg_type AS t"
            + " JOIN pg_catalog.pg_namespace AS n ON n.oid = t.typnamespace"
            + " LEFT JOIN pg_catalog.pg_class AS c ON c.oid = t.typrelid"
            + " WHERE n.nspname <> 'pg_toast'"
            + " AND (t.typrelid = 0 OR c.relkind = 'c')";

    private static final String UNPRIVILEGED_FILTER =
            " AND pg_catalog.has_type_privilege(t.oid, 'USAGE'::text)";

    /**
     * pgjdbc's TypeInfoCache core type list plus the uuid and xml it adds per connection; its
     * array-to-element conversion covers only these.
     */
    private static final Set<Integer> PGJDBC_CORE_TYPES = Set.of(
            Oid.INT2, Oid.INT4, Oid.OID, Oid.INT8, Oid.MONEY, Oid.NUMERIC, Oid.FLOAT4,
            Oid.FLOAT8, Oid.CHAR, Oid.BPCHAR, Oid.VARCHAR, Oid.VARBIT, Oid.TEXT, Oid.NAME,
            Oid.BYTEA, Oid.BOOL, Oid.BIT, Oid.DATE, Oid.TIME, Oid.TIMETZ, Oid.TIMESTAMP,
            Oid.TIMESTAMPTZ, Oid.REFCURSOR, Oid.JSON, Oid.JSONB, Oid.POINT, Oid.BOX, Oid.UUID,
            Oid.XML);

    private static final String[] TYPE_COLUMNS = {
        "TYPE_NAME", "DATA_TYPE", "PRECISION", "LITERAL_PREFIX", "LITERAL_SUFFIX",
        "CREATE_PARAMS", "NULLABLE", "CASE_SENSITIVE", "SEARCHABLE", "UNSIGNED_ATTRIBUTE",
        "FIXED_PREC_SCALE", "AUTO_INCREMENT", "LOCAL_TYPE_NAME", "MINIMUM_SCALE",
        "MAXIMUM_SCALE", "SQL_DATA_TYPE", "SQL_DATETIME_SUB", "NUM_PREC_RADIX"
    };

    private static final int[] TYPE_TYPES = {
        Oid.VARCHAR, Oid.INT2, Oid.INT4, Oid.VARCHAR, Oid.VARCHAR,
        Oid.VARCHAR, Oid.INT2, Oid.BOOL, Oid.INT2, Oid.BOOL,
        Oid.BOOL, Oid.BOOL, Oid.VARCHAR, Oid.INT2, Oid.INT2,
        Oid.INT4, Oid.INT4, Oid.INT4
    };

    private record Row(int dataType, int sortKey, String[] cells) {
    }

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdTypeInfo(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each type the session may use, ordered by JDBC type code and,
     * within a code, by element type OID for arrays and by their own OID for other types,
     * with the three synthetic serial rows next to their base types. The metadata answers
     * follow pgjdbc 42.7.13. There is no catalog argument, so there is no empty-catalog
     * answer.
     *
     * @return the rows described by the JDBC getTypeInfo contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getTypeInfo() throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            String sql = queries.hideUnprivileged() ? TYPES_SQL + UNPRIVILEGED_FILTER : TYPES_SQL;
            TypeLookup lookup = connection.typeLookup();
            List<Row> rows = new ArrayList<>();
            try (ResultSet results = queries.query(sql)) {
                while (results.next()) {
                    String name = results.getString("typname");
                    int typeOid = (int) results.getLong("oid");
                    PgType type = TypeTable.find(typeOid, lookup);
                    int dataType = type != null ? type.sqlType() : Types.OTHER;
                    int base = switchBase(typeOid, type);
                    rows.add(new Row(dataType, sortKey(typeOid, type),
                            cells(name, typeOid, dataType, base)));
                    String serial = serialName(name);
                    if (serial != null) {
                        String[] alias = cells(serial, typeOid, dataType, base);
                        alias[11] = "t";
                        rows.add(new Row(dataType, sortKey(typeOid, type), alias));
                    }
                }
            }
            rows.sort(Comparator.comparingInt(Row::dataType).thenComparingInt(Row::sortKey));
            List<String[]> cells = new ArrayList<>(rows.size());
            for (Row row : rows) {
                cells.add(row.cells());
            }
            return queries.memory(TYPE_COLUMNS, TYPE_TYPES, cells);
        } finally {
            connection.lock.unlock();
        }
    }

    /**
     * Returns the OID pgjdbc's per-type switch works on: the element OID of an array whose
     * elements are core types, else the type's own OID. Zero means the switch sees the array
     * OID itself and falls through to the defaults, with no conversion for arrays of
     * non-core types such as {@code _interval}.
     */
    private static int switchBase(int typeOid, PgType type) {
        if (type == null || !type.isArray()) {
            return typeOid;
        }
        return PGJDBC_CORE_TYPES.contains(type.elementOid()) ? type.elementOid() : 0;
    }

    /**
     * Returns the order key: an array sorts by the OID of its element type, core or not, and
     * every other type by its own OID.
     */
    private static int sortKey(int typeOid, PgType type) {
        return type != null && type.isArray() ? type.elementOid() : typeOid;
    }

    private static String[] cells(String name, int typeOid, int dataType, int base) {
        boolean quoted = requiresQuoting(dataType);
        String[] cells = new String[18];
        cells[0] = name;
        cells[1] = Integer.toString(dataType);
        cells[2] = Integer.toString(base == 0 ? 0 : TypeTable.maximumPrecision(base));
        cells[3] = quoted ? "'" : null;
        cells[4] = quoted ? "'" : null;
        cells[5] = null;
        cells[6] = "1";
        cells[7] = base == 0 || TypeTable.isCaseSensitive(base) ? "t" : "f";
        cells[8] = "3";
        cells[9] = base != 0 && TypeTable.isSigned(base) ? "f" : "t";
        cells[10] = "f";
        cells[11] = "f";
        cells[12] = null;
        cells[13] = "0";
        cells[14] = typeOid == Oid.NUMERIC ? "1000" : "0";
        cells[15] = null;
        cells[16] = null;
        cells[17] = "10";
        return cells;
    }

    /** pgjdbc's requiresQuotingSqlType list. */
    private static boolean requiresQuoting(int sqlType) {
        switch (sqlType) {
            case Types.BIGINT:
            case Types.DOUBLE:
            case Types.FLOAT:
            case Types.INTEGER:
            case Types.REAL:
            case Types.SMALLINT:
            case Types.TINYINT:
            case Types.NUMERIC:
            case Types.DECIMAL:
                return false;
            default:
                return true;
        }
    }

    private static String serialName(String typname) {
        switch (typname) {
            case "int4": return "serial";
            case "int8": return "bigserial";
            case "int2": return "smallserial";
            default: return null;
        }
    }
}