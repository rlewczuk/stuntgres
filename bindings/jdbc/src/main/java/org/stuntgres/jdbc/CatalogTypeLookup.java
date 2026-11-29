package org.stuntgres.jdbc;

import java.sql.SQLException;
import java.sql.Types;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeLookup;
import org.stuntgres.core.TypeTable;
import org.stuntgres.pq.PqResult;

/** Looks up catalog types and caches answers for one connection, with its lock held. */
final class CatalogTypeLookup implements TypeLookup {
    private static final String BY_OID = """
        SELECT t.typname, n.nspname, t.typtype, t.typcategory, t.typelem, t.typarray, t.typdelim,
               pg_catalog.pg_type_is_visible(t.oid) AS visible, e.typdelim AS elemdelim
          FROM pg_catalog.pg_type t
          JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
          LEFT JOIN pg_catalog.pg_type e ON e.oid = t.typelem
         WHERE t.oid = $1
        """;
    private static final String BY_QUALIFIED_NAME = """
            SELECT t.oid, t.typarray FROM pg_catalog.pg_type t
              JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
             WHERE t.typname = $1 AND n.nspname = $2
            """;
    private static final String BY_VISIBLE_NAME = """
            SELECT t.oid, t.typarray FROM pg_catalog.pg_type t
             WHERE t.typname = $1 AND pg_catalog.pg_type_is_visible(t.oid)
            """;
    private static final Oids MISSING_NAME = new Oids(0, 0);

    private final ConnOwnSql connection;
    private Map<Integer, PgType> byOid;
    private Map<Integer, Integer> typelem;
    private Map<String, Oids> byName;

    CatalogTypeLookup(ConnOwnSql connection) {
        this.connection = connection;
    }

    /** {@inheritDoc} */
    @Override
    public PgType byOid(int oid) throws SQLException {
        Integer key = oid;
        if (byOid != null) {
            PgType cached = byOid.get(key);
            // A stored null is a completed lookup, unlike an absent key.
            if (cached != null || byOid.containsKey(key)) {
                return cached;
            }
        }
        PqResult result = connection.queryOwn(BY_OID, Integer.toUnsignedString(oid));
        PgType type = result.rowCount() == 0 ? null : describe(oid, result);
        if (byOid == null) {
            byOid = new HashMap<>();
            typelem = new HashMap<>();
        }
        byOid.put(key, type);
        typelem.put(key, result.rowCount() == 0 ? 0 : readOid(result, 4));
        return type;
    }

    /** {@inheritDoc} */
    @Override
    public PgType elementOf(PgType type) throws SQLException {
        if (TypeTable.byOid(type.oid()) != null) {
            return TypeLookup.super.elementOf(type);
        }
        int elementOid = type.isArray() ? type.elementOid() : cachedElementOid(type.oid());
        return elementOid == 0 ? null : TypeTable.find(elementOid, this);
    }

    private int cachedElementOid(int oid) throws SQLException {
        byOid(oid);
        Integer element = typelem.get(oid);
        return element == null ? 0 : element;
    }

    /** {@inheritDoc} */
    @Override
    public int oidByName(String name) throws SQLException {
        boolean array = name.endsWith("[]");
        Oids oids = findByName(name, array);
        return array ? oids.arrayOid() : oids.oid();
    }

    /** {@inheritDoc} */
    @Override
    public int arrayOidByElementName(String elementName) throws SQLException {
        if (elementName.endsWith("[]")) {
            return 0;
        }
        return findByName(elementName, false).arrayOid();
    }

    private static PgType describe(int oid, PqResult row) {
        String rawName = row.string(0, 0);
        String name = rawName;
        if (!"t".equals(row.string(0, 7)) || !rawName.equals(rawName.toLowerCase(Locale.ROOT))) {
            name = quote(row.string(0, 1)) + "." + quote(rawName);
        }
        String objectName = "t".equals(row.string(0, 7)) ? rawName : name;
        int arrayOid = readOid(row, 5);
        int elementOid = "A".equals(row.string(0, 3)) ? readOid(row, 4) : 0;
        if (elementOid != 0) {
            return new PgType(oid, name, name, Types.ARRAY, "java.sql.Array", arrayOid,
                    elementOid, row.string(0, 8).charAt(0));
        }
        int sqlType = switch (row.string(0, 2)) {
            case "c" -> Types.STRUCT;
            case "d" -> Types.DISTINCT;
            case "e" -> Types.VARCHAR;
            default -> Types.OTHER;
        };
        String className = rawName.equals("hstore") ? "java.util.Map" : "java.lang.String";
        return new PgType(oid, name, objectName, sqlType, className, arrayOid, 0,
                row.string(0, 6).charAt(0));
    }

    private static int readOid(PqResult row, int column) {
        return Integer.parseUnsignedInt(row.string(0, column));
    }

    private static String quote(String name) {
        return '"' + name.replace("\"", "\"\"") + '"';
    }

    private Oids findByName(String input, boolean array) throws SQLException {
        if (byName != null) {
            Oids cached = byName.get(input);
            if (cached != null) {
                return cached;
            }
        }
        // A well-formed quoted identifier ends in a quote, not in an array suffix.
        String name = array ? input.substring(0, input.length() - 2) : input;
        Oids oids = queryName(name);
        if (byName == null) {
            byName = new HashMap<>();
        }
        byName.put(input, oids);
        return oids;
    }

    private Oids queryName(String input) throws SQLException {
        if (input.indexOf('\0') >= 0) {
            return MISSING_NAME;
        }
        int separator = schemaSeparator(input);
        String name = component(input.substring(separator + 1));
        if (name == null) {
            return MISSING_NAME;
        }
        PqResult result;
        if (separator < 0) {
            result = connection.queryOwn(BY_VISIBLE_NAME, name);
        } else {
            String schema = component(input.substring(0, separator));
            if (schema == null) {
                return MISSING_NAME;
            }
            result = connection.queryOwn(BY_QUALIFIED_NAME, name, schema);
        }
        return result.rowCount() == 0 ? MISSING_NAME : new Oids(readOid(result, 0),
                readOid(result, 1));
    }

    private static int schemaSeparator(String input) {
        boolean quoted = false;
        for (int i = 0; i < input.length(); i++) {
            char c = input.charAt(i);
            if (c == '"') {
                quoted = !quoted;
            } else if (c == '.' && !quoted) {
                return i;
            }
        }
        return -1;
    }

    private static String component(String input) {
        if (input.isEmpty()) {
            return null;
        }
        if (input.charAt(0) != '"') {
            return input.indexOf('"') < 0 ? input.toLowerCase(Locale.ROOT) : null;
        }
        int end = input.length() - 1;
        if (end <= 1 || input.charAt(end) != '"') {
            return null;
        }
        for (int i = 1; i < end; i++) {
            if (input.charAt(i) == '"' && (++i == end || input.charAt(i) != '"')) {
                return null;
            }
        }
        return input.substring(1, end).replace("\"\"", "\"");
    }

    private record Oids(int oid, int arrayOid) {
    }
}
