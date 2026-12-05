package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.List;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeLookup;
import org.stuntgres.core.TypeTable;

/**
 * The metadata object's column answers: one row per live column of every table, partitioned
 * table, view, foreign table and materialized view that the patterns select, with the type,
 * size, nullability, default, comment and identity facts PostgreSQL records. The query runs
 * under the connection lock; the empty and foreign catalog answers take the same lock and
 * return the same column shape with no rows.
 */
final class DbmdColumns {
    private static final String COLUMNS_SQL =
            "SELECT t.nspname, t.relname, t.attname, t.atttypid, t.atttypmod, t.attnotnull,"
            + " t.attnum, t.attidentity, t.attgenerated, t.adsrc, t.description,"
            + " t.typtypmod, t.typbasetype"
            + " FROM ("
            + "SELECT n.nspname, c.relname, a.attname, a.atttypid, a.atttypmod,"
            + " a.attnotnull OR (ty.typtype = 'd' AND ty.typnotnull) AS attnotnull,"
            + " row_number() OVER (PARTITION BY a.attrelid ORDER BY a.attnum) AS attnum,"
            + " a.attidentity, a.attgenerated,"
            + " pg_catalog.pg_get_expr(def.adbin, def.adrelid) AS adsrc,"
            + " dsc.description, ty.typtypmod, ty.typbasetype"
            + " FROM pg_catalog.pg_namespace AS n"
            + " JOIN pg_catalog.pg_class AS c ON c.relnamespace = n.oid"
            + " JOIN pg_catalog.pg_attribute AS a ON a.attrelid = c.oid"
            + " JOIN pg_catalog.pg_type AS ty ON ty.oid = a.atttypid"
            + " LEFT JOIN pg_catalog.pg_attrdef AS def"
            + " ON def.adrelid = a.attrelid AND def.adnum = a.attnum"
            + " LEFT JOIN pg_catalog.pg_description AS dsc"
            + " ON dsc.objoid = c.oid AND dsc.objsubid = a.attnum"
            + " AND dsc.classoid = 'pg_catalog.pg_class'::regclass"
            + " WHERE c.relkind IN ('r', 'p', 'v', 'f', 'm')"
            + " AND a.attnum > 0 AND NOT a.attisdropped";

    private static final String SCHEMA_FILTER = " AND n.nspname LIKE ?";
    private static final String TABLE_FILTER = " AND c.relname LIKE ?";
    private static final String DERIVED_END = ") AS t";
    private static final String COLUMN_FILTER = " WHERE t.attname LIKE ?";
    private static final String COLUMNS_ORDER = " ORDER BY t.nspname, t.relname, t.attnum";

    private static final String[] COLUMN_NAMES = {
        "TABLE_CAT", "TABLE_SCHEM", "TABLE_NAME", "COLUMN_NAME", "DATA_TYPE",
        "TYPE_NAME", "COLUMN_SIZE", "BUFFER_LENGTH", "DECIMAL_DIGITS", "NUM_PREC_RADIX",
        "NULLABLE", "REMARKS", "COLUMN_DEF", "SQL_DATA_TYPE", "SQL_DATETIME_SUB",
        "CHAR_OCTET_LENGTH", "ORDINAL_POSITION", "IS_NULLABLE", "SCOPE_CATALOG",
        "SCOPE_SCHEMA", "SCOPE_TABLE", "SOURCE_DATA_TYPE", "IS_AUTOINCREMENT",
        "IS_GENERATEDCOLUMN"
    };

    private static final int[] COLUMN_TYPES = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.INT2,
        Oid.VARCHAR, Oid.INT4, Oid.VARCHAR, Oid.INT4, Oid.INT4,
        Oid.INT4, Oid.VARCHAR, Oid.VARCHAR, Oid.INT4, Oid.INT4,
        Oid.INT4, Oid.INT4, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.VARCHAR, Oid.INT2, Oid.VARCHAR, Oid.VARCHAR
    };

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdColumns(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each live column of the matching tables, partitioned tables,
     * views, foreign tables and materialized views, ordered by schema, relation and
     * position. A null schema, table or column pattern matches every name; a catalog other
     * than the connection's answers with the same columns and no rows.
     *
     * @param catalog a catalog name, or null for the connection's own catalog
     * @param schemaPattern a schema name pattern, or null for every schema
     * @param tableNamePattern a relation name pattern, or null for every relation
     * @param columnNamePattern a column name pattern, or null for every column
     * @return the rows described by the JDBC getColumns contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getColumns(String catalog, String schemaPattern, String tableNamePattern,
            String columnNamePattern) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(COLUMN_NAMES, COLUMN_TYPES, List.of());
            }
            String currentCatalog = connection.getCatalog();
            StringBuilder sql = new StringBuilder(COLUMNS_SQL);
            List<String> parameters = new ArrayList<>(3);
            if (schemaPattern != null) {
                sql.append(SCHEMA_FILTER);
                parameters.add(schemaPattern);
            }
            if (tableNamePattern != null) {
                sql.append(TABLE_FILTER);
                parameters.add(tableNamePattern);
            }
            sql.append(DERIVED_END);
            if (columnNamePattern != null) {
                sql.append(COLUMN_FILTER);
                parameters.add(columnNamePattern);
            }
            sql.append(COLUMNS_ORDER);
            TypeLookup lookup = connection.typeLookup();
            List<String[]> rows = new ArrayList<>();
            try (ResultSet results = queries.query(sql.toString(), parameters.toArray(new String[0]))) {
                while (results.next()) {
                    rows.add(columnRow(results, currentCatalog, lookup));
                }
            }
            return queries.memory(COLUMN_NAMES, COLUMN_TYPES, rows);
        } finally {
            connection.lock.unlock();
        }
    }

    private static String[] columnRow(ResultSet results, String catalog, TypeLookup lookup)
            throws SQLException {
        int typeOid = (int) results.getLong("atttypid");
        int baseTypeOid = (int) results.getLong("typbasetype");
        int typeMod = results.getInt("atttypmod");
        int typtypmod = results.getInt("typtypmod");
        PgType type = TypeTable.find(typeOid, lookup);
        int sqlType = type != null ? type.sqlType() : Types.OTHER;
        String typeName = type != null ? type.name() : "unknown";
        String adsrc = results.getString("adsrc");
        if (adsrc != null && adsrc.contains("nextval(")) {
            if ("int4".equals(typeName)) {
                typeName = "serial";
            } else if ("int8".equals(typeName)) {
                typeName = "bigserial";
            } else if ("int2".equals(typeName)) {
                typeName = "smallserial";
            }
        }
        int decimalDigits;
        int columnSize;
        if (sqlType == Types.DISTINCT) {
            decimalDigits = TypeTable.scale(baseTypeOid, typeMod);
            if (typtypmod == -1) {
                columnSize = TypeTable.precision(baseTypeOid, typeMod);
            } else if (baseTypeOid == Oid.NUMERIC) {
                decimalDigits = TypeTable.scale(baseTypeOid, typtypmod);
                columnSize = TypeTable.precision(baseTypeOid, typtypmod);
            } else {
                columnSize = typtypmod;
            }
        } else {
            decimalDigits = TypeTable.scale(typeOid, typeMod);
            columnSize = TypeTable.precision(typeOid, typeMod);
            if (sqlType != Types.NUMERIC && columnSize == 0) {
                columnSize = TypeTable.displaySize(typeOid, typeMod);
            }
        }
        String decimalDigitsText = ((sqlType == Types.NUMERIC || sqlType == Types.DECIMAL)
                && typeMod == -1) ? null : Integer.toString(decimalDigits);
        String sourceType = null;
        if (baseTypeOid != 0) {
            PgType baseType = TypeTable.find(baseTypeOid, lookup);
            sourceType = Integer.toString(baseType != null ? baseType.sqlType() : Types.OTHER);
        }
        String identity = results.getString("attidentity");
        if (identity != null && identity.isEmpty()) {
            identity = null;
        }
        String generated = results.getString("attgenerated");
        if (generated != null && generated.isEmpty()) {
            generated = null;
        }
        boolean notNull = results.getBoolean("attnotnull");
        return new String[] {
            catalog,
            results.getString("nspname"),
            results.getString("relname"),
            results.getString("attname"),
            Integer.toString(sqlType),
            typeName,
            Integer.toString(columnSize),
            null,
            decimalDigitsText,
            "bit".equals(typeName) || "varbit".equals(typeName) ? "2" : "10",
            notNull ? "0" : "1",
            results.getString("description"),
            adsrc,
            null,
            null,
            hasOctetLength(sqlType) ? Integer.toString(columnSize) : null,
            Integer.toString(results.getInt("attnum")),
            notNull ? "NO" : "YES",
            null,
            null,
            null,
            sourceType,
            (adsrc != null && adsrc.contains("nextval(")) || identity != null ? "YES" : "NO",
            generated != null ? "YES" : "NO"
        };
    }

    private static boolean hasOctetLength(int sqlType) {
        switch (sqlType) {
            case Types.CHAR:
            case Types.VARCHAR:
            case Types.LONGVARCHAR:
            case Types.NCHAR:
            case Types.NVARCHAR:
            case Types.LONGNVARCHAR:
            case Types.CLOB:
            case Types.NCLOB:
            case Types.BINARY:
            case Types.VARBINARY:
            case Types.LONGVARBINARY:
            case Types.BLOB:
                return true;
            default:
                return false;
        }
    }
}