package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.stuntgres.testing.JdbcAsserts.assertSqlState;

import java.sql.SQLException;
import java.sql.Types;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.stuntgres.core.Oid;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TestData;
import org.stuntgres.core.TypeLookup;
import org.stuntgres.core.TypeTable;
import org.stuntgres.pq.PqResult;
import org.stuntgres.testing.DatabaseTest;
import org.stuntgres.testing.Mode;
import org.stuntgres.testing.Modes;
import org.stuntgres.testing.TestDatabase;
import org.stuntgres.util.PSQLException;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class CatalogTypeLookupTest {
    private static final int UNKNOWN_OID = 999999;

    @BeforeAll
    static void createTypes(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            connection.execOwn("CREATE TYPE mood AS ENUM ('sad', 'ok', 'happy')");
            connection.execOwn("CREATE DOMAIN posint AS int4 CHECK (VALUE > 0)");
            connection.execOwn("CREATE TYPE pair AS (a int4, b text)");
            connection.execOwn("CREATE SCHEMA s2");
            connection.execOwn("CREATE TYPE s2.color AS ENUM ('red')");
            connection.execOwn("CREATE TYPE \"Mixed Case\" AS ENUM ('x')");
            connection.execOwn("CREATE EXTENSION hstore");
        });
    }

    @Test
    void enumByOid(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            int oid = fixtureOid(connection, "public.mood");
            PgType type = TypeTable.find(oid, connection.typeLookup());
            assertNotNull(type);
            assertEquals(oid, type.oid());
            assertEquals("mood", type.name());
            assertEquals("mood", type.pgObjectName());
            assertEquals(Types.VARCHAR, type.sqlType());
            assertEquals("java.lang.String", type.className());
            assertFalse(type.isArray());
            assertEquals(fixtureOid(connection, "public.mood[]"), type.arrayOid());
        });
    }

    @Test
    void arrayByOid(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            int oid = fixtureOid(connection, "public.mood[]");
            PgType type = connection.typeLookup().byOid(oid);
            assertNotNull(type);
            assertEquals(oid, type.oid());
            assertEquals("_mood", type.name());
            assertEquals("_mood", type.pgObjectName());
            assertEquals(Types.ARRAY, type.sqlType());
            assertEquals("java.sql.Array", type.className());
            assertTrue(type.isArray());
            assertEquals(fixtureOid(connection, "public.mood"), type.elementOid());
            assertEquals(',', type.delimiter());
        });
    }

    @Test
    void compositeAndDomain(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            TypeLookup lookup = connection.typeLookup();
            assertEquals(Types.STRUCT, lookup.byOid(fixtureOid(connection, "public.pair"))
                    .sqlType());
            assertEquals(Types.DISTINCT, lookup.byOid(fixtureOid(connection, "public.posint"))
                    .sqlType());

            connection.execOwn("CREATE DOMAIN lookup_array_domain AS int4[]");
            int domainOid = fixtureOid(connection, "public.lookup_array_domain");
            int companionOid = fixtureOid(connection, "public.lookup_array_domain[]");
            assertNotEquals(domainOid, companionOid);

            // Pinned pgjdbc getSQLType and getJavaClass distinguish the domain and companion.
            // getPGArrayType and getPGArrayElement link them. The domain's own catalog
            // delimiter and getArrayDelimiter on the companion both give a comma.
            PgType domain = lookup.byOid(domainOid);
            assertNotNull(domain);
            assertEquals(Types.DISTINCT, domain.sqlType());
            assertEquals("java.lang.String", domain.className());
            assertFalse(domain.isArray());
            assertEquals(0, domain.elementOid());
            assertEquals(companionOid, domain.arrayOid());
            assertEquals(',', domain.delimiter());

            PgType companion = lookup.byOid(companionOid);
            assertNotNull(companion);
            assertEquals(Types.ARRAY, companion.sqlType());
            assertEquals("java.sql.Array", companion.className());
            assertTrue(companion.isArray());
            assertEquals(domainOid, companion.elementOid());
            assertEquals(',', companion.delimiter());
            // The domain has no typelem; its companion array links back to the domain.
            assertNull(lookup.elementOf(domain));
            assertSame(domain, lookup.elementOf(companion));
        });
    }

    @Test
    void qualifiedNames(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            TypeLookup lookup = connection.typeLookup();
            PgType color = lookup.byOid(fixtureOid(connection, "s2.color"));
            assertEquals("\"s2\".\"color\"", color.name());
            assertEquals("\"s2\".\"color\"", color.pgObjectName());
            PgType mixed = lookup.byOid(fixtureOid(connection, "public.\"Mixed Case\""));
            assertEquals("\"public\".\"Mixed Case\"", mixed.name());
            // A visible type: the PGobject name is the bare typname (types-user.tsv).
            assertEquals("Mixed Case", mixed.pgObjectName());

            String quoted = "s2.\"dot.\"\"name[]\"";
            connection.execOwn("CREATE TYPE " + quoted + " AS ENUM ('x')");
            int oid = fixtureOid(connection, quoted);
            PgType type = lookup.byOid(oid);
            assertEquals("\"s2\".\"dot.\"\"name[]\"", type.name());
            assertEquals(oid, lookup.oidByName(type.name()));
            int companionOid = fixtureOid(connection, quoted + "[]");
            assertEquals(companionOid, lookup.oidByName(type.name() + "[]"));
            assertEquals(companionOid, lookup.arrayOidByElementName(type.name()));
            assertEquals(0, lookup.arrayOidByElementName(type.name() + "[]"));
        });
    }

    @Test
    void elementOf(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            TypeLookup lookup = connection.typeLookup();
            int moodOid = fixtureOid(connection, "public.mood");
            int arrayOid = fixtureOid(connection, "public.mood[]");
            PgType mood = lookup.byOid(moodOid);
            PgType array = lookup.byOid(arrayOid);
            assertSame(mood, lookup.elementOf(array));
            assertNull(lookup.elementOf(mood));
            assertNull(lookup.elementOf(lookup.byOid(fixtureOid(connection, "public.pair"))));

            // Built-in links come from the table, not a query.
            PgType name = lookup.elementOf(TypeTable.byName("name"));
            assertNotNull(name);
            assertEquals(Oid.CHAR, name.oid());
            PgType nameArray = lookup.elementOf(TypeTable.byName("_name"));
            assertNotNull(nameArray);
            assertEquals(Oid.NAME, nameArray.oid());

            // The call reads the cache and does not replace a descriptor by a new instance.
            assertSame(array, lookup.byOid(arrayOid));
            assertSame(mood, lookup.byOid(moodOid));
        });
    }

    @Test
    void unknownOid(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            assertOidAbsent(connection, UNKNOWN_OID);
            TypeLookup lookup = connection.typeLookup();
            // Pinned pgjdbc: getPGType(999999) returned null, getSQLType returned OTHER
            // (1111), and getJavaClass returned java.lang.String. No descriptor exists.
            assertNull(lookup.byOid(UNKNOWN_OID));
            int uncached = fixtureOid(connection, "public.mood");
            connection.execOwn("BEGIN");
            try {
                assertSqlState(PSQLException.class, "22012",
                        () -> connection.execOwn("SELECT 1/0"));
                assertSqlState(PSQLException.class, "25P02", () -> lookup.byOid(uncached));
                assertNull(lookup.byOid(UNKNOWN_OID));
            } finally {
                connection.execOwn("ROLLBACK");
            }
            assertEquals(uncached, lookup.byOid(uncached).oid());
        });
    }

    @Test
    void oidByName(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            TypeLookup lookup = connection.typeLookup();
            int mood = fixtureOid(connection, "public.mood");
            for (String name : new String[] {"mood", "MOOD", "public.mood"}) {
                assertEquals(mood, lookup.oidByName(name), name);
            }
            assertEquals(fixtureOid(connection, "s2.color"), lookup.oidByName("s2.color"));
            assertEquals(0, lookup.oidByName("color"));
            assertEquals(fixtureOid(connection, "public.\"Mixed Case\""),
                    lookup.oidByName("\"Mixed Case\""));
            assertEquals(fixtureOid(connection, "public.mood[]"), lookup.oidByName("mood[]"));
            assertEquals(0, lookup.oidByName("nosuch"));

            connection.execOwn("BEGIN");
            try {
                for (String name : new String[] {"no such.thing", "\"mood[]", "public.", "\0"}) {
                    assertEquals(0, lookup.oidByName(name), name);
                }
                PqResult witness = connection.execOwn("SELECT 1");
                assertEquals(1, witness.rowCount());
                assertEquals("1", witness.string(0, 0));
            } finally {
                connection.execOwn("ROLLBACK");
            }
        });
    }

    @Test
    void arrayOidByElementName(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            TypeLookup lookup = connection.typeLookup();
            // Pinned pgjdbc getPGArrayType and getPGType differ (types-byname.tsv:61).
            assertEquals(0, lookup.arrayOidByElementName("INT4[]"));
            assertEquals(1007, lookup.oidByName("INT4[]"));
            assertEquals(0, lookup.arrayOidByElementName("INT4[]"));
            assertEquals(1007, lookup.oidByName("INT4[]"));

            assertEquals(fixtureOid(connection, "public.mood[]"),
                    lookup.arrayOidByElementName("mood"));
            assertEquals(0, lookup.arrayOidByElementName("nosuch"));
        });
    }

    @Test
    void recordedNames(TestDatabase db) throws SQLException {
        withConnection(db, connection -> {
            // The lookup only admits visible unqualified names; include the recorded color.
            connection.execOwn("SET search_path TO public, s2");
            TypeLookup lookup = connection.typeLookup();
            for (String[] row : TestData.rows("types-byname.tsv")) {
                String name = TestData.unescape(row[0]);
                if (TypeTable.byName(name) == null) {
                    int expected = recordedOid(connection, Integer.parseUnsignedInt(row[1]));
                    assertEquals(expected, TypeTable.oidByName(name, lookup), name);
                }
            }
            PgType hstore = lookup.byOid(fixtureOid(connection, "public.hstore"));
            assertEquals(Types.OTHER, hstore.sqlType());
            assertEquals("java.util.Map", hstore.className());
        });
    }

    @Test
    void cache(TestDatabase db) throws SQLException {
        withConnection(db, warm -> {
            String dropName = "lookup_cache_drop";
            String createName = "lookup_cache_create";
            warm.execOwn("CREATE TYPE " + dropName + " AS ENUM ('x')");
            int oid = fixtureOid(warm, "public." + dropName);
            int arrayOid = fixtureOid(warm, "public." + dropName + "[]");
            TypeLookup lookup = warm.typeLookup();
            PgType cached = lookup.byOid(oid);
            assertNotNull(cached);
            assertEquals(oid, lookup.oidByName(dropName));
            assertEquals(0, lookup.oidByName(createName));

            withConnection(db, peer -> {
                peer.execOwn("DROP TYPE " + dropName);
                assertOidAbsent(peer, oid);
                peer.execOwn("CREATE TYPE " + createName + " AS ENUM ('x')");
            });

            assertSame(cached, lookup.byOid(oid));
            assertEquals(arrayOid, lookup.arrayOidByElementName(dropName));
            assertEquals(0, lookup.arrayOidByElementName(createName));
            assertEquals(0, lookup.oidByName(createName));
            withConnection(db, fresh -> {
                TypeLookup freshLookup = fresh.typeLookup();
                assertNull(freshLookup.byOid(oid));
                assertEquals(0, freshLookup.oidByName(dropName));
                assertEquals(fixtureOid(fresh, "public." + createName),
                        freshLookup.oidByName(createName));
                assertEquals(fixtureOid(fresh, "public." + createName + "[]"),
                        freshLookup.arrayOidByElementName(createName));
            });
        });
    }

    private static int recordedOid(PgConnection connection, int oid) throws SQLException {
        String fixture = switch (oid) {
            case 18729 -> "public.mood";
            case 18728 -> "public.mood[]";
            case 18736 -> "public.posint";
            case 18735 -> "public.posint[]";
            case 18743 -> "public.pair";
            case 18742 -> "public.pair[]";
            case 18749 -> "s2.color";
            case 18748 -> "s2.color[]";
            case 18745 -> "public.\"Mixed Case\"";
            case 18744 -> "public.\"Mixed Case\"[]";
            case 16550 -> "public.hstore";
            case 16555 -> "public.hstore[]";
            default -> null;
        };
        return fixture == null ? oid : fixtureOid(connection, fixture);
    }

    private static int fixtureOid(PgConnection connection, String fixture) throws SQLException {
        PqResult result = connection.queryOwn("SELECT $1::regtype::oid", fixture);
        assertEquals(1, result.rowCount(), fixture);
        return Integer.parseUnsignedInt(result.string(0, 0));
    }

    private static void assertOidAbsent(PgConnection connection, int oid) throws SQLException {
        PqResult result = connection.queryOwn("SELECT oid FROM pg_catalog.pg_type WHERE oid = $1",
                Integer.toUnsignedString(oid));
        assertEquals(0, result.rowCount());
    }

    private static void withConnection(TestDatabase db, OnConnection action) throws SQLException {
        try (PgConnection connection = (PgConnection) db.connect()) {
            connection.lock.lock();
            try {
                action.run(connection);
            } finally {
                connection.lock.unlock();
            }
        }
    }

    @FunctionalInterface
    private interface OnConnection {
        void run(PgConnection connection) throws SQLException;
    }
}
