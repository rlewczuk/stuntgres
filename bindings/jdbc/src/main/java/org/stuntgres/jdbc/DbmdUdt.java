package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeLookup;
import org.stuntgres.core.TypeTable;

/**
 * The metadata object's user-defined type and client information answers: the UDT statement
 * is assembled under the connection lock and its rows completed and sorted in memory,
 * while the client info answer is the literal application name row.
 */
final class DbmdUdt {
    private static final String UDTS_SQL =
            "SELECT pg_catalog.current_database()::text AS \"TYPE_CAT\","
                    + " ns.nspname::text AS \"TYPE_SCHEM\","
                    + " t.typname::text AS \"TYPE_NAME\","
                    + " CASE WHEN t.typtype = 'd' THEN 2001 ELSE 2002 END AS \"DATA_TYPE\","
                    + " pg_catalog.obj_description(t.oid, 'pg_type') AS \"REMARKS\","
                    + " t.typbasetype::bigint AS \"BASE_TYPE\""
                    + " FROM pg_catalog.pg_type AS t"
                    + " JOIN pg_catalog.pg_namespace AS ns ON ns.oid = t.typnamespace"
                    + " WHERE ns.nspname <> 'pg_catalog' AND ns.nspname <> 'pg_toast'";

    private static final String TYPES_ALL = " AND t.typtype IN ('c', 'd')";
    private static final String TYPES_STRUCT = " OR t.typtype = 'c'";
    private static final String TYPES_DISTINCT = " OR t.typtype = 'd'";
    private static final String TYPE_NAME_FILTER = " AND t.typname::text LIKE ?";
    private static final String SCHEMA_FILTER = " AND ns.nspname::text LIKE ?";
    private static final String UNPRIVILEGED_FILTER =
            " AND pg_catalog.has_type_privilege(t.oid, 'USAGE'::text)";

    private static final String[] UDT_NAMES = {
        "TYPE_CAT", "TYPE_SCHEM", "TYPE_NAME", "CLASS_NAME", "DATA_TYPE", "REMARKS",
        "BASE_TYPE"
    };

    private static final int[] EMPTY_TYPE_OIDS = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.INT4, Oid.VARCHAR, Oid.INT2
    };

    private static final int[] UDT_TYPE_OIDS = {
        Oid.NAME, Oid.NAME, Oid.NAME, Oid.TEXT, Oid.INT4, Oid.TEXT, Oid.INT4
    };

    private static final String[] CLIENT_NAMES = {
        "NAME", "MAX_LEN", "DEFAULT_VALUE", "DESCRIPTION"
    };

    private static final int[] CLIENT_TYPE_OIDS = {
        Oid.VARCHAR, Oid.INT4, Oid.VARCHAR, Oid.VARCHAR
    };

    private static final String APPLICATION_NAME = "ApplicationName";

    private static final String APPLICATION_NAME_DESCRIPTION =
            "Name of the application that uses this connection.";

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdUdt(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each composite type and domain in a non-system schema, selected
     * by the schema and type name patterns, with the JDBC type code, comment and domain
     * base type. A dotted type name carries its own schema prefix and replaces the schema
     * pattern; a foreign catalog answers no rows.
     *
     * @param catalog a catalog name, or null for any catalog
     * @param schemaPattern a schema name pattern, or null for any schema
     * @param typeNamePattern a type name pattern, or null for any name
     * @param types the JDBC type codes to include, or null for STRUCT and DISTINCT
     * @return the rows described by the JDBC getUDTs contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getUDTs(String catalog, String schemaPattern, String typeNamePattern,
            int[] types) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(UDT_NAMES, EMPTY_TYPE_OIDS, List.of());
            }
            String schema = schemaPattern;
            String name = typeNamePattern;
            int first = name == null ? -1 : name.indexOf('.');
            int last = name == null ? -1 : name.lastIndexOf('.');
            if (first >= 0) {
                schema = first == last
                        ? name.substring(0, first) : name.substring(first + 1, last);
                name = name.substring(last + 1);
            }
            List<String> parameters = new ArrayList<>(2);
            StringBuilder sql = new StringBuilder(UDTS_SQL);
            appendTypes(sql, types);
            if (name != null) {
                sql.append(TYPE_NAME_FILTER);
                parameters.add(name);
            }
            if (schema != null) {
                sql.append(SCHEMA_FILTER);
                parameters.add(schema);
            }
            if (queries.hideUnprivileged()) {
                sql.append(UNPRIVILEGED_FILTER);
            }
            TypeLookup lookup = connection.typeLookup();
            List<String[]> rows = new ArrayList<>();
            try (ResultSet results = queries.query(sql.toString(),
                    parameters.toArray(new String[0]))) {
                while (results.next()) {
                    rows.add(cells(results, lookup));
                }
            }
            rows.sort(Comparator.comparing((String[] row) -> row[4])
                    .thenComparing(row -> row[1])
                    .thenComparing(row -> row[2]));
            return queries.memory(UDT_NAMES, UDT_TYPE_OIDS, rows);
        } finally {
            connection.lock.unlock();
        }
    }

    /**
     * Returns the single client info property this driver exposes: the application name,
     * with the server's maximum name length, an empty default value and the description of
     * the property.
     *
     * @return the row described by the JDBC getClientInfoProperties contract
     * @throws SQLException when the connection is closed or the name length query fails
     */
    ResultSet getClientInfoProperties() throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            List<String[]> rows = new ArrayList<>(1);
            rows.add(new String[] {APPLICATION_NAME, Integer.toString(queries.maxNameLength()), "",
                    APPLICATION_NAME_DESCRIPTION});
            return queries.memory(CLIENT_NAMES, CLIENT_TYPE_OIDS, rows);
        } finally {
            connection.lock.unlock();
        }
    }

    private static void appendTypes(StringBuilder sql, int[] types) {
        if (types == null) {
            sql.append(TYPES_ALL);
            return;
        }
        sql.append(" AND (false");
        for (int type : types) {
            if (type == Types.STRUCT) {
                sql.append(TYPES_STRUCT);
            } else if (type == Types.DISTINCT) {
                sql.append(TYPES_DISTINCT);
            }
        }
        sql.append(')');
    }

    private static String[] cells(ResultSet results, TypeLookup lookup) throws SQLException {
        String[] row = new String[UDT_NAMES.length];
        row[0] = results.getString(1);
        row[1] = results.getString(2);
        row[2] = results.getString(3);
        int dataType = results.getInt(4);
        row[4] = Integer.toString(dataType);
        row[5] = results.getString(5);
        if (dataType == Types.DISTINCT) {
            PgType base = TypeTable.find((int) results.getLong(6), lookup);
            row[6] = Integer.toString(base != null ? base.sqlType() : Types.OTHER);
        }
        return row;
    }
}