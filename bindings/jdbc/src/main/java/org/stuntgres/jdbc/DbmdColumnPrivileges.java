package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.stuntgres.core.Oid;

/**
 * The metadata object's column-privilege answers: one row per privilege on each live column of
 * the matching ordinary tables, with the grantor, grantee and grant option. A table's
 * privileges supply the defaults and its column privileges replace whole privilege maps, as
 * the reference driver merges them. The query runs under the connection lock; a foreign or
 * empty catalog answer takes the same lock and returns the eight-column shape with no rows.
 */
final class DbmdColumnPrivileges {
    private static final String COLUMN_PRIVILEGES_SQL =
            "SELECT n.nspname, c.relname, r.rolname, c.relacl::text AS relacl,"
            + " a.attacl::text AS attacl, a.attname"
            + " FROM pg_catalog.pg_namespace AS n"
            + " JOIN pg_catalog.pg_class AS c ON c.relnamespace = n.oid"
            + " JOIN pg_catalog.pg_roles AS r ON r.oid = c.relowner"
            + " JOIN pg_catalog.pg_attribute AS a ON a.attrelid = c.oid"
            + " WHERE c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped";

    private static final String SCHEMA_FILTER = " AND n.nspname = ?";
    private static final String TABLE_FILTER = " AND c.relname = ?";
    private static final String COLUMN_FILTER = " AND a.attname LIKE ?";
    private static final String COLUMN_PRIVILEGES_ORDER = " ORDER BY a.attname";

    private static final String[] PRIVILEGE_COLUMNS = {
        "TABLE_CAT", "TABLE_SCHEM", "TABLE_NAME", "COLUMN_NAME",
        "GRANTOR", "GRANTEE", "PRIVILEGE", "IS_GRANTABLE"
    };

    private static final int[] PRIVILEGE_TYPES = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR
    };

    private static final String OWNER_PRIVILEGES = "arwdDxt";

    private record Grant(String grantor, boolean grantable) { }

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdColumnPrivileges(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each privilege held on each live column of the matching ordinary
     * tables, ordered by column name and then privilege name. A null schema or table matches
     * every name; both values are plain names compared for equality. A null column pattern
     * matches every column, while the empty pattern matches none. A catalog other than the
     * connection's answers with the same columns and no rows.
     *
     * @param catalog a catalog name, or null for the connection's own catalog
     * @param schema a schema name, or null for every schema
     * @param table a table name, or null for every table
     * @param columnNamePattern a column name pattern, or null for every column
     * @return the rows described by the JDBC getColumnPrivileges contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getColumnPrivileges(String catalog, String schema, String table,
            String columnNamePattern) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(PRIVILEGE_COLUMNS, PRIVILEGE_TYPES, List.of());
            }
            String currentCatalog = connection.getCatalog();
            StringBuilder sql = new StringBuilder(COLUMN_PRIVILEGES_SQL);
            List<String> parameters = new ArrayList<>(3);
            if (schema != null) {
                sql.append(SCHEMA_FILTER);
                parameters.add(schema);
            }
            if (table != null) {
                sql.append(TABLE_FILTER);
                parameters.add(table);
            }
            if (columnNamePattern != null) {
                sql.append(COLUMN_FILTER);
                parameters.add(columnNamePattern);
            }
            sql.append(COLUMN_PRIVILEGES_ORDER);
            List<String[]> rows = new ArrayList<>();
            try (ResultSet results = queries.query(sql.toString(), parameters.toArray(new String[0]))) {
                while (results.next()) {
                    addRows(results, currentCatalog, rows);
                }
            }
            return queries.memory(PRIVILEGE_COLUMNS, PRIVILEGE_TYPES, rows);
        } finally {
            connection.lock.unlock();
        }
    }

    private static void addRows(ResultSet results, String catalog, List<String[]> rows)
            throws SQLException {
        String schema = results.getString("nspname");
        String table = results.getString("relname");
        String owner = results.getString("rolname");
        String column = results.getString("attname");
        Map<String, Map<String, List<Grant>>> permissions =
                parseAcl(results.getString("relacl"), owner);
        permissions.putAll(parseAcl(results.getString("attacl"), owner));
        String[] names = permissions.keySet().toArray(new String[0]);
        Arrays.sort(names);
        for (String name : names) {
            for (Map.Entry<String, List<Grant>> grantee : permissions.get(name).entrySet()) {
                for (Grant grant : grantee.getValue()) {
                    rows.add(new String[] {
                        catalog, schema, table, column,
                        grant.grantor(), grantee.getKey(), name,
                        owner.equals(grantee.getKey()) || grant.grantable() ? "YES" : "NO"
                    });
                }
            }
        }
    }

    private static Map<String, Map<String, List<Grant>>> parseAcl(String aclText, String owner) {
        String acl = aclText;
        if (acl == null || acl.isEmpty()) {
            acl = "{" + owner + "=" + OWNER_PRIVILEGES + "/" + owner + "}";
        }
        Map<String, Map<String, List<Grant>>> permissions = new HashMap<>();
        for (String element : splitAcl(acl)) {
            addAcl(element, permissions);
        }
        return permissions;
    }

    private static List<String> splitAcl(String acl) {
        int start = acl.startsWith("{") ? 1 : 0;
        int end = acl.length();
        if (end > start && acl.endsWith("}")) {
            end--;
        }
        List<String> elements = new ArrayList<>();
        boolean quoted = false;
        char previous = ' ';
        int begin = start;
        for (int i = start; i < end; i++) {
            char character = acl.charAt(i);
            if (character == '"' && previous != '\\') {
                quoted = !quoted;
            } else if (character == ',' && !quoted) {
                elements.add(unquote(acl.substring(begin, i)));
                begin = i + 1;
            }
            previous = character;
        }
        elements.add(unquote(acl.substring(begin, end)));
        return elements;
    }

    private static String unquote(String element) {
        if (element.length() > 1 && element.startsWith("\"") && element.endsWith("\"")) {
            return element.substring(1, element.length() - 1);
        }
        return element;
    }

    private static void addAcl(String element,
            Map<String, Map<String, List<Grant>>> permissions) {
        int equal = element.lastIndexOf('=');
        if (equal < 0) {
            return;
        }
        String grantee = element.substring(0, equal);
        if (grantee.isEmpty()) {
            grantee = "PUBLIC";
        }
        int slash = element.lastIndexOf('/');
        String privileges;
        String grantor = null;
        if (slash > equal) {
            privileges = element.substring(equal + 1, slash);
            grantor = element.substring(slash + 1);
        } else {
            privileges = element.substring(equal + 1);
        }
        for (int i = 0; i < privileges.length(); i++) {
            char letter = privileges.charAt(i);
            if (letter == '*') {
                continue;
            }
            boolean grantable =
                    i + 1 < privileges.length() && privileges.charAt(i + 1) == '*';
            Map<String, List<Grant>> grantees = permissions.computeIfAbsent(
                    privilegeName(letter), name -> new HashMap<>());
            grantees.computeIfAbsent(grantee, name -> new ArrayList<>())
                    .add(new Grant(grantor, grantable));
        }
    }

    private static String privilegeName(char letter) {
        switch (letter) {
            case 'a':
                return "INSERT";
            case 'r':
            case 'p':
                return "SELECT";
            case 'w':
                return "UPDATE";
            case 'd':
                return "DELETE";
            case 'D':
                return "TRUNCATE";
            case 'R':
                return "RULE";
            case 'x':
                return "REFERENCES";
            case 't':
                return "TRIGGER";
            case 'X':
                return "EXECUTE";
            case 'U':
                return "USAGE";
            case 'C':
                return "CREATE";
            case 'T':
                return "CREATE TEMP";
            default:
                return "UNKNOWN";
        }
    }
}