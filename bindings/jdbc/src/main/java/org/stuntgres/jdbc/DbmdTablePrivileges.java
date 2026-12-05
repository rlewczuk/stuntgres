package org.stuntgres.jdbc;

import java.sql.ResultSet;
import java.sql.SQLException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import org.stuntgres.core.ArrayText;
import org.stuntgres.core.Oid;

/**
 * The metadata object's table privilege answers: one row per relation, grantee and privilege
 * that the catalog records, with the grantor, the grantee and whether the privilege is
 * grantable. The ACL is read as text and expanded in this class, so a relation without a
 * stored ACL shows its owner's implicit privileges. The query runs under the connection
 * lock; the foreign and empty catalog answers take the same lock and return the same seven
 * columns with no rows.
 */
final class DbmdTablePrivileges {
    private static final String TABLE_PRIVILEGES_SQL =
            "SELECT n.nspname, c.relname, r.rolname, c.relacl"
                    + " FROM pg_catalog.pg_namespace AS n"
                    + " JOIN pg_catalog.pg_class AS c ON c.relnamespace = n.oid"
                    + " JOIN pg_catalog.pg_roles AS r ON r.oid = c.relowner"
                    + " WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f')";

    private static final String SCHEMA_FILTER = " AND n.nspname LIKE ?";
    private static final String TABLE_FILTER = " AND c.relname LIKE ?";
    private static final String TABLE_PRIVILEGES_ORDER = " ORDER BY n.nspname, c.relname";

    private static final String[] COLUMN_NAMES = {
        "TABLE_CAT", "TABLE_SCHEM", "TABLE_NAME", "GRANTOR", "GRANTEE", "PRIVILEGE",
        "IS_GRANTABLE"
    };

    private static final int[] COLUMN_TYPES = {
        Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR, Oid.VARCHAR,
        Oid.VARCHAR
    };

    private static final String DEFAULT_ACL_PRIVILEGES = "arwdDxt";

    private record Grant(String grantor, String grantable) {
    }

    private final PgConnection connection;
    private final DbmdQueries queries;

    DbmdTablePrivileges(PgConnection connection, DbmdQueries queries) {
        this.connection = connection;
        this.queries = queries;
    }

    /**
     * Returns one row for each privilege of each relation matching the catalog, schema
     * pattern and table name pattern, ordered by schema, name, privilege and grantee. A
     * null schema pattern or table name pattern matches every schema or name, and an empty
     * pattern matches no name. The grantee is the role name, or {@code PUBLIC} for a grant
     * to everyone; the grantor falls back to the relation owner; the owner's own rows are
     * always grantable. A relation without a stored ACL shows the owner's implicit
     * privileges. A catalog other than the connection's answers with the same columns and
     * no rows.
     *
     * @param catalog a catalog name, or null for the connection's own catalog
     * @param schemaPattern a schema name pattern, or null for every schema
     * @param tableNamePattern a table name pattern, or null for every name
     * @return the rows described by the JDBC getTablePrivileges contract
     * @throws SQLException when the connection is closed or the query fails
     */
    ResultSet getTablePrivileges(String catalog, String schemaPattern,
            String tableNamePattern) throws SQLException {
        connection.lock.lock();
        try {
            connection.checkOpen();
            if (queries.otherCatalog(catalog)) {
                return queries.memory(COLUMN_NAMES, COLUMN_TYPES, List.of());
            }
            StringBuilder sql = new StringBuilder(TABLE_PRIVILEGES_SQL);
            List<String> parameters = new ArrayList<>(2);
            if (schemaPattern != null) {
                sql.append(SCHEMA_FILTER);
                parameters.add(schemaPattern);
            }
            if (tableNamePattern != null) {
                sql.append(TABLE_FILTER);
                parameters.add(tableNamePattern);
            }
            sql.append(TABLE_PRIVILEGES_ORDER);
            String currentCatalog = connection.getCatalog();
            List<String[]> rows = new ArrayList<>();
            try (ResultSet results = queries.query(sql.toString(),
                    parameters.toArray(new String[0]))) {
                while (results.next()) {
                    appendRows(rows, currentCatalog, results.getString(1), results.getString(2),
                            results.getString(3), results.getString(4));
                }
            }
            return queries.memory(COLUMN_NAMES, COLUMN_TYPES, rows);
        } finally {
            connection.lock.unlock();
        }
    }

    private static List<String> aclItems(String acl) throws SQLException {
        List<String> items = new ArrayList<>();
        for (Object element : ArrayText.parse(acl, ',')) {
            if (element instanceof String item) {
                items.add(item);
            }
        }
        return items;
    }

    private static String unquote(String name) {
        if (name.length() < 2 || name.charAt(0) != '"'
                || name.charAt(name.length() - 1) != '"') {
            return name;
        }
        return name.substring(1, name.length() - 1).replace("\"\"", "\"");
    }

    private static String privilegeName(char letter) {
        return switch (letter) {
            case 'a' -> "INSERT";
            case 'r', 'p' -> "SELECT";
            case 'w' -> "UPDATE";
            case 'd' -> "DELETE";
            case 'D' -> "TRUNCATE";
            case 'R' -> "RULE";
            case 'x' -> "REFERENCES";
            case 't' -> "TRIGGER";
            case 'X' -> "EXECUTE";
            case 'U' -> "USAGE";
            case 'C' -> "CREATE";
            case 'T' -> "CREATE TEMP";
            default -> "UNKNOWN";
        };
    }

    private static int indexOutsideQuotes(String text, char target, int from) {
        boolean quoted = false;
        for (int i = from; i < text.length(); i++) {
            char current = text.charAt(i);
            if (current == '"') {
                quoted = !quoted;
            } else if (current == target && !quoted) {
                return i;
            }
        }
        return -1;
    }

    private static void addAclItem(String item,
            Map<String, Map<String, List<Grant>>> privileges) {
        int separator = indexOutsideQuotes(item, '=', 0);
        if (separator < 0) {
            return;
        }
        String grantee = unquote(item.substring(0, separator));
        if (grantee.isEmpty()) {
            grantee = "PUBLIC";
        }
        int slash = indexOutsideQuotes(item, '/', separator + 1);
        String letters;
        String grantor;
        if (slash < 0) {
            letters = item.substring(separator + 1);
            grantor = null;
        } else {
            letters = item.substring(separator + 1, slash);
            grantor = unquote(item.substring(slash + 1));
        }
        for (int i = 0; i < letters.length(); i++) {
            char letter = letters.charAt(i);
            if (letter == '*') {
                continue;
            }
            boolean grantable = i + 1 < letters.length() && letters.charAt(i + 1) == '*';
            String privilege = privilegeName(letter);
            privileges.computeIfAbsent(privilege, name -> new LinkedHashMap<>())
                    .computeIfAbsent(grantee, name -> new ArrayList<>())
                    .add(new Grant(grantor, grantable ? "YES" : "NO"));
        }
    }

    private static void appendRows(List<String[]> rows, String catalog, String schema,
            String table, String owner, String acl) throws SQLException {
        Map<String, Map<String, List<Grant>>> privileges = new TreeMap<>();
        if (acl == null) {
            String name = Identifiers.quote(owner);
            addAclItem(name + "=" + DEFAULT_ACL_PRIVILEGES + "/" + name, privileges);
        } else {
            for (String item : aclItems(acl)) {
                addAclItem(item, privileges);
            }
        }
        for (Map.Entry<String, Map<String, List<Grant>>> privilege : privileges.entrySet()) {
            for (Map.Entry<String, List<Grant>> grantee : privilege.getValue().entrySet()) {
                for (Grant grant : grantee.getValue()) {
                    String grantor = grant.grantor() == null ? owner : grant.grantor();
                    String grantable = owner.equals(grantee.getKey())
                            ? "YES"
                            : grant.grantable();
                    rows.add(new String[] {
                        catalog, schema, table, grantor, grantee.getKey(),
                        privilege.getKey(), grantable
                    });
                }
            }
        }
    }
}