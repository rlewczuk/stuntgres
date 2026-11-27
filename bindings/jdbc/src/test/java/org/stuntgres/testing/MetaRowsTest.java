package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.sql.Connection;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.util.Locale;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

@DatabaseTest
@Modes({Mode.ORACLE, Mode.SERVER, Mode.NATIVE})
class MetaRowsTest {
    private static final String FIXTURE = "/org/stuntgres/jdbc/dbmd/fixture.txt";

    @BeforeAll
    static void load(TestDatabase db) throws SQLException, IOException {
        MetaFixture.load(db);
    }

    @Test
    void render(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            try (ResultSet rs = stmt.executeQuery(
                    "SELECT 1::int4 AS a, 'x|y'::text AS b, NULL::text AS c")) {
                assertEquals("a:4|b:12|c:12\n1|x\\|y|null", MetaRows.of(db).render(rs));
                assertTrue(rs.isClosed());
                assertFalse(stmt.isClosed());
            }
            try (ResultSet rs = stmt.executeQuery(
                    "SELECT 'slash' || pg_catalog.chr(92) || 'line' || pg_catalog.chr(10) || 'end' AS escaped")) {
                assertEquals("escaped:12\nslash\\\\line\\nend", MetaRows.of(db).render(rs));
            }
        }
    }

    @Test
    void masks(TestDatabase db) throws SQLException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            try (ResultSet rs = stmt.executeQuery("""
                    SELECT "schema", pg_catalog.current_database()::text AS db_name,
                           CURRENT_USER::text AS user_name, specific, redact
                    FROM (VALUES (2, 'Md2'::text, 'other_456'::text, NULL::text),
                                 (1, 'md1', 'call_123', 'secret'),
                                 (3, 'public', 'skip_789', 'dropped'))
                         AS input(seq, "schema", specific, redact)
                    ORDER BY seq
                    """)) {
                MetaRows rows = MetaRows.of(db).keep("schema", "md1", "Md2")
                        .mask("_\\d+$", "_<oid>").maskColumn("redact");
                assertEquals("schema:12|db_name:12|user_name:12|specific:12|redact:12\n"
                        + "md1|<db>|<user>|call_<oid>|*\n"
                        + "Md2|<db>|<user>|other_<oid>|null", rows.render(rs));
            }
            try (ResultSet rs = stmt.executeQuery("""
                    SELECT '[' || pg_catalog.current_database()::text || ']' AS db_name,
                           '[' || CURRENT_USER::text || ']' AS user_name, 'x|y'::text AS raw
                    """)) {
                String dbCell = "[" + db.name() + "]";
                String userCell = "[" + db.user() + "]";
                MetaRows rows = MetaRows.of(db).mask("^x\\|y$", "masked").keep("raw", "x|y");
                assertEquals("db_name:12|user_name:12|raw:12\n"
                        + dbCell + "|" + userCell + "|masked", rows.render(rs));
            }
        }
    }

    @Test
    void assertSection(TestDatabase db) throws SQLException, IOException {
        try (Connection conn = db.connect(); Statement stmt = conn.createStatement()) {
            try (ResultSet rs = stmt.executeQuery("""
                    SELECT n.nspname, p.prokind, p.proname
                    FROM pg_catalog.pg_proc p
                    JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
                    WHERE n.nspname IN ('md1', 'Md2')
                    ORDER BY 1, 2, 3
                    """)) {
                MetaRows.of(db).assertSection(FIXTURE, "routines", rs);
                assertTrue(rs.isClosed());
            }

            for (String section : new String[] {"routines", "absent"}) {
                try (ResultSet rs = stmt.executeQuery("SELECT 1::int4 AS a WHERE FALSE")) {
                    String message = assertThrows(AssertionError.class,
                            () -> MetaRows.of(db).assertSection(FIXTURE, section, rs)).getMessage();
                    assertTrue(rs.isClosed());
                    assertTrue(message.contains(FIXTURE), message);
                    assertTrue(message.contains(section), message);
                    String actualMarker = "\nActual:\n";
                    int actualStart = message.indexOf(actualMarker);
                    assertTrue(actualStart >= 0, message);
                    assertEquals("a:4", message.substring(actualStart + actualMarker.length()), message);
                    if (section.equals("routines")) {
                        assertTrue(message.contains("nspname:12|prokind:1|proname:12"), message);
                    } else {
                        assertTrue(message.toLowerCase(Locale.ROOT).contains("missing"), message);
                    }
                }
            }
        }
    }
}
