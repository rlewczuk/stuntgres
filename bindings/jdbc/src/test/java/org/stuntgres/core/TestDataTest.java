package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;

import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;
import org.stuntgres.util.PGobject;

@UnitTest
class TestDataTest {
    @Test
    void escapes() {
        assertEquals("a\tb\nc\\dé", TestData.unescape("a\\tb\\nc\\\\d\\u00e9"));
        assertNull(TestData.unescape("\\N"));
        assertEquals("\\N", TestData.escape(null));
        assertEquals("\\t\\n\\\\\\u0001", TestData.escape("\t\n\\\u0001"));
        assertEquals("\uD83D\uDE00", TestData.escape("\uD83D\uDE00"));
        assertEquals("\\ud83d", TestData.escape("\uD83D"));
    }

    @Test
    void repr() throws Exception {
        assertEquals("null", Repr.of(null));
        assertEquals("String:a\\tb", Repr.of("a\tb"));
        assertEquals("Integer:5", Repr.of(5));
        assertEquals("Double:0x1.8p0", Repr.of(1.5d));
        assertEquals("Float:0x1.8p0", Repr.of(1.5f));
        assertEquals("byte[]:00ff", Repr.of(new byte[] {0, -1}));
        assertEquals("Timestamp:5/5000000", Repr.of(new java.sql.Timestamp(5)));
        assertEquals("Date:7", Repr.of(new java.sql.Date(7)));
        assertEquals("Integer[Integer:1,null]", Repr.of(new Integer[] {1, null}));
        assertEquals("LocalDate:2020-01-02", Repr.of(java.time.LocalDate.of(2020, 1, 2)));

        PGobject pgobject = new PGobject();
        pgobject.setType("json");
        pgobject.setValue("{}");
        assertEquals("org.stuntgres.util.PGobject:json:{}", Repr.of(pgobject));
        assertEquals("x", Repr.of(new Repr.Raw("x")));
        assertEquals("!SQLException|22003", Repr.error(new java.sql.SQLException("m", "22003")));
        assertEquals("!IllegalStateException|-", Repr.error(new IllegalStateException()));
        assertEquals("0a", Repr.hex(new byte[] {10}));
    }
}
