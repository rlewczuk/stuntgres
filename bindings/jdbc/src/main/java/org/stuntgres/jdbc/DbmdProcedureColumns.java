package org.stuntgres.jdbc;

import java.sql.DatabaseMetaData;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Types;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeLookup;
import org.stuntgres.core.TypeTable;

/**
 * The metadata object's procedure-column answers: for each routine the patterns select, a
 * row for the return value, a row for each argument in position order and a row for each
 * attribute of a composite return type, ordered by schema and routine name. Four catalog
 * queries run under the connection lock and are merged here; a catalog other than the
 * connection's answers with the same columns and no rows.
 */
final class DbmdProcedureColumns {
    private static final String ROUTINES_SQL =
            "SELECT n.nspname, p.proname, p.prorettype, rt.typtype,"
            + " (p.proargmodes IS NOT NULL), p.oid::bigint"
            + " FROM pg_catalog.pg_proc p"
            + " JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace"
            + " JOIN pg_catalog.pg_type rt ON rt.oid = p.prorettype";

    private static final String ALL_ARGUMENTS_SQL =
            "SELECT p.oid::bigint, u.position::int, u.type_oid, u.mode,"
            + " coalesce(p.proargnames[u.position::int], '$' || u.position::int)"
            + " FROM pg_catalog.pg_proc p"
            + " JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace"
            // Multi-array unnest must stay unqualified: the server rewrites only that name.
            + " CROSS JOIN LATERAL unnest(p.proallargtypes, p.proargmodes)"
            + " WITH ORDINALITY AS u(type_oid, mode, position)"
            + " WHERE p.proallargtypes IS NOT NULL";

    private static final String PLAIN_ARGUMENTS_SQL =
            "SELECT p.oid::bigint, s.position, p.proargtypes[s.position - 1], 'i',"
            + " coalesce(p.proargnames[s.position], '$' || s.position)"
            + " FROM pg_catalog.pg_proc p"
            + " JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace"
            + " CROSS JOIN LATERAL pg_catalog.generate_series(1, p.pronargs) AS s(position)"
            + " WHERE p.proallargtypes IS NULL";

    private static final String ATTRIBUTES_SQL =
            "SELECT p.oid::bigint, a.attname, a.atttypid"
            + " FROM pg_catalog.pg_proc p"
            + " JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace"
            + " JOIN pg_catalog.pg_type rt ON rt.oid = p.prorettype"
            + " JOIN pg_catalog.pg_attribute a ON a.attrelid = rt.typrelid"
            + " WHERE rt.typtype = 'c' AND a.attnum > 0 AND NOT a.attisdropped";

    private static final String ROUTINES_ORDER = " ORDER BY n.nspname, p.proname, p.oid::text";
    private static final String ATTRIBUTES_ORDER = " ORDER BY p.oid, a.attnum";

    private static final String[] COLUMN_NAMES = {
        "PROCEDURE_CAT", "PROCEDURE_SCHEM", "PROCEDURE_NAME", "COLUMN_NAME",
        "COLUMN_TYPE", "DATA_TYPE", "TYPE_NAME", "PRECISION", "LENGTH", "SCALE",
        "RADIX", "NULLABLE", "REMARKS", "COLUMN_DEF", "SQL_DATA_TYPE",
        "SQL_DATETIME_SUB", "CHAR_OCTET_LENGTH", "ORDINAL_POSITION", "IS_NULLABLE",
        "SPECIFIC_NAME"
    };

    private static final int[] COLUMN_TYPES = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.INT2, Oid.INT2, Oid.VARCHAR, Oid.INT4, Oid.INT4, Oid.INT2,
        Oid.INT2, Oid.INT2, Oid.VARCHAR, Oid.VARCHAR, Oid.INT4,
        Oid.INT4, Oid.INT4, Oid.INT4, Oid.VARCHAR, Oid.VARCHAR
    };

    private record Routine(long oid, String schema, String name, int returnType, char typtype,
            boolean hasModes) { }

    private record Argument(int position, int typeOid, char mode, String name) { }

    private record Attribute(String name, int typeOid) { }

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdProcedureColumns(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each return value, argument and composite attribute of the
     * matching routines, ordered by schema and routine name, with arguments in position
     * order and attributes in attribute-number order. A null schema or procedure pattern
     * matches every name; a catalog other than the connection's answers with the same
     * columns and no rows. The column pattern is accepted and ignored, because pgjdbc
     * 42.7.13 does not filter on it: a deviation from design section 5.1 rule 2, recorded
     * for this method.
     *
     * @param catalog a catalog name, or null for the connection's own catalog
     * @param schemaPattern a schema name pattern, or null for every schema
     * @param procedureNamePattern a routine name pattern, or null for every routine
     * @param columnNamePattern a column name pattern, accepted and ignored
     * @return the rows described by the JDBC getProcedureColumns contract
     * @throws SQLException when the connection is closed or a query fails
     */
    ResultSet getProcedureColumns(String catalog, String schemaPattern,
            String procedureNamePattern, String columnNamePattern) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(COLUMN_NAMES, COLUMN_TYPES, List.of());
            }
            String currentCatalog = connection.getCatalog();
            TypeLookup lookup = connection.typeLookup();
            List<Routine> routines = readRoutines(schemaPattern, procedureNamePattern);
            Map<Long, List<Argument>> arguments =
                    readArguments(schemaPattern, procedureNamePattern);
            Map<Long, List<Attribute>> attributes =
                    readAttributes(schemaPattern, procedureNamePattern);
            return queries.memory(COLUMN_NAMES, COLUMN_TYPES,
                    rows(currentCatalog, routines, arguments, attributes, lookup));
        } finally {
            connection.lock.unlock();
        }
    }

    private List<Routine> readRoutines(String schemaPattern, String procedureNamePattern)
            throws SQLException {
        StringBuilder sql = new StringBuilder(ROUTINES_SQL);
        List<String> parameters = new ArrayList<>(2);
        appendFilters(sql, parameters, false, schemaPattern, procedureNamePattern);
        sql.append(ROUTINES_ORDER);
        List<Routine> routines = new ArrayList<>();
        try (ResultSet results = queries.query(sql.toString(), parameters.toArray(new String[0]))) {
            while (results.next()) {
                routines.add(new Routine(results.getLong(6), results.getString(1),
                        results.getString(2), results.getInt(3),
                        results.getString(4).charAt(0), results.getBoolean(5)));
            }
        }
        return routines;
    }

    private Map<Long, List<Argument>> readArguments(String schemaPattern,
            String procedureNamePattern) throws SQLException {
        Map<Long, List<Argument>> arguments = new HashMap<>();
        readArguments(ALL_ARGUMENTS_SQL, schemaPattern, procedureNamePattern, arguments);
        readArguments(PLAIN_ARGUMENTS_SQL, schemaPattern, procedureNamePattern, arguments);
        for (List<Argument> list : arguments.values()) {
            list.sort(Comparator.comparingInt(Argument::position));
        }
        return arguments;
    }

    private void readArguments(String statement, String schemaPattern,
            String procedureNamePattern, Map<Long, List<Argument>> arguments)
            throws SQLException {
        StringBuilder sql = new StringBuilder(statement);
        List<String> parameters = new ArrayList<>(2);
        appendFilters(sql, parameters, true, schemaPattern, procedureNamePattern);
        try (ResultSet results = queries.query(sql.toString(), parameters.toArray(new String[0]))) {
            while (results.next()) {
                arguments.computeIfAbsent(results.getLong(1), key -> new ArrayList<>())
                        .add(new Argument(results.getInt(2), results.getInt(3),
                                results.getString(4).charAt(0), results.getString(5)));
            }
        }
    }

    private Map<Long, List<Attribute>> readAttributes(String schemaPattern,
            String procedureNamePattern) throws SQLException {
        StringBuilder sql = new StringBuilder(ATTRIBUTES_SQL);
        List<String> parameters = new ArrayList<>(2);
        appendFilters(sql, parameters, true, schemaPattern, procedureNamePattern);
        sql.append(ATTRIBUTES_ORDER);
        Map<Long, List<Attribute>> attributes = new HashMap<>();
        try (ResultSet results = queries.query(sql.toString(), parameters.toArray(new String[0]))) {
            while (results.next()) {
                attributes.computeIfAbsent(results.getLong(1), key -> new ArrayList<>())
                        .add(new Attribute(results.getString(2), results.getInt(3)));
            }
        }
        return attributes;
    }

    private static void appendFilters(StringBuilder sql, List<String> parameters,
            boolean hasWhere, String schemaPattern, String procedureNamePattern) {
        if (schemaPattern != null) {
            sql.append(hasWhere ? " AND n.nspname LIKE ?" : " WHERE n.nspname LIKE ?");
            parameters.add(schemaPattern);
            hasWhere = true;
        }
        if (procedureNamePattern != null) {
            sql.append(hasWhere ? " AND p.proname LIKE ?" : " WHERE p.proname LIKE ?");
            parameters.add(procedureNamePattern);
        }
    }

    private static List<String[]> rows(String catalog, List<Routine> routines,
            Map<Long, List<Argument>> arguments, Map<Long, List<Attribute>> attributes,
            TypeLookup lookup) throws SQLException {
        List<String[]> rows = new ArrayList<>();
        for (Routine routine : routines) {
            if (hasReturnValue(routine)) {
                String[] row = baseRow(catalog, routine);
                row[3] = "returnValue";
                row[4] = Integer.toString(DatabaseMetaData.procedureColumnReturn);
                setType(row, routine.returnType(), lookup);
                row[17] = "0";
                rows.add(row);
            }
            for (Argument argument : arguments.getOrDefault(routine.oid(), List.of())) {
                String[] row = baseRow(catalog, routine);
                row[3] = argument.name();
                row[4] = Integer.toString(columnType(argument.mode()));
                setType(row, argument.typeOid(), lookup);
                row[17] = Integer.toString(argument.position());
                rows.add(row);
            }
            for (Attribute attribute : attributes.getOrDefault(routine.oid(), List.of())) {
                String[] row = baseRow(catalog, routine);
                row[3] = attribute.name();
                row[4] = Integer.toString(DatabaseMetaData.procedureColumnResult);
                setType(row, attribute.typeOid(), lookup);
                row[17] = "0";
                rows.add(row);
            }
        }
        return rows;
    }

    private static boolean hasReturnValue(Routine routine) {
        char typtype = routine.typtype();
        return typtype == 'b' || typtype == 'd' || typtype == 'e'
                || (typtype == 'p' && !routine.hasModes());
    }

    private static int columnType(char mode) {
        switch (mode) {
            case 'b':
                return DatabaseMetaData.procedureColumnInOut;
            case 'o':
                return DatabaseMetaData.procedureColumnOut;
            case 't':
                return DatabaseMetaData.procedureColumnReturn;
            default:
                return DatabaseMetaData.procedureColumnIn;
        }
    }

    private static String[] baseRow(String catalog, Routine routine) {
        String[] row = new String[COLUMN_NAMES.length];
        row[0] = catalog;
        row[1] = routine.schema();
        row[2] = routine.name();
        row[11] = Integer.toString(DatabaseMetaData.procedureNullableUnknown);
        row[18] = "";
        row[19] = routine.name() + "_" + routine.oid();
        return row;
    }

    private static void setType(String[] row, int typeOid, TypeLookup lookup)
            throws SQLException {
        PgType type = TypeTable.find(typeOid, lookup);
        row[5] = Integer.toString(type != null ? type.sqlType() : Types.OTHER);
        row[6] = type != null ? type.name() : "unknown";
    }
}