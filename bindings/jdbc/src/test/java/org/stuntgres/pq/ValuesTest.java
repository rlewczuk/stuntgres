package org.stuntgres.pq;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.nio.charset.StandardCharsets;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ValuesTest {
    @Test
    void exceptionKinds() {
        assertEquals(1, PqException.NOT_LOADED);
        assertEquals(2, PqException.LOAD_FAILED);
        assertEquals(3, PqException.UNSUPPORTED_PLATFORM);
        assertEquals(4, PqException.OUT_OF_MEMORY);
        assertEquals(5, PqException.CLOSED);
        assertEquals(6, PqException.BAD_ARGUMENT);
        assertEquals(7, PqException.TOO_LARGE);
        assertEquals(8, PqException.CALL_FAILED);
        assertEquals(9, PqException.CONNECT_FAILED);
        assertEquals(10, PqException.UNSUPPORTED);

        PqException closed = new PqException(PqException.CLOSED, "m");
        assertEquals(5, closed.kind());
        assertEquals("m", closed.getMessage());
        Throwable cause = new IllegalStateException("cause");
        assertSame(cause, new PqException(8, "m", cause).getCause());
        assertEquals("zażółć", new PqException(8, utf8("zażółć")).getMessage());
    }

    @Test
    void cstring() throws PqException {
        assertEquals(0, PqText.cstring("", "x").length);
        assertArrayEquals(new byte[] {
            0x7a, 0x61, (byte) 0xc5, (byte) 0xbc, 0x20,
            (byte) 0xf0, (byte) 0x9f, (byte) 0x98, (byte) 0x80,
        }, PqText.cstring("zaż 😀", "x"));
        PqException error = assertThrows(PqException.class,
            () -> PqText.cstring("a\0b", "the statement"));
        assertEquals(6, error.kind());
        assertEquals("the statement contains a NUL character", error.getMessage());
        assertArrayEquals(utf8("lone ? surrogate"),
            PqText.cstring("lone \uD800 surrogate", "x"));
    }

    @Test
    void checkNoNul() throws PqException {
        PqText.checkNoNul(new byte[] {1, 2}, "parameter $2");
        PqException error = assertThrows(PqException.class,
            () -> PqText.checkNoNul(new byte[] {1, 0}, "parameter $2"));
        assertEquals(6, error.kind());
        assertEquals("parameter $2 contains a NUL character", error.getMessage());
    }

    @Test
    void decode() {
        assertEquals("bc", PqText.decode(utf8("abc"), 1, 2));
        assertEquals("", PqText.decode(utf8("abc"), 1, 0));
        assertEquals("caf\uFFFD",
            PqText.decode(new byte[] {'c', 'a', 'f', (byte) 0xe9}, 0, 4));
    }

    @Test
    void field() {
        byte[] packed = utf8("SERROR\0C22012\0Mdivision by zero\0");
        assertEquals("22012", PqText.field(packed, 'C'));
        assertEquals("division by zero", PqText.field(packed, 'M'));
        assertNull(PqText.field(packed, 'H'));
        assertNull(PqText.field(new byte[0], 'C'));
    }

    @Test
    void trimNewlines() {
        assertEquals("a", PqText.trimNewlines("a\n\n"));
        assertEquals("a\nb", PqText.trimNewlines("a\nb\n"));
        assertEquals("", PqText.trimNewlines(""));
    }

    @Test
    void conninfo() {
        assertEquals("host='h' dbname='it\\'s' password='a\\\\b' options=''",
            new Conninfo().add("host", "h").add("dbname", "it's")
                .add("password", "a\\b").add("options", "").toString());
    }

    @Test
    void notice() {
        byte[] packed = utf8("SNOTICE\0C00000\0Mhello 42\0");
        PqNotice notice = new PqNotice(packed, utf8("NOTICE:  hello 42\n"));
        assertEquals("NOTICE:  hello 42", notice.message());
        assertEquals("NOTICE:  hello 42", notice.toString());
        assertEquals("00000", notice.field('C'));
        assertNull(notice.field('D'));
    }

    @Test
    void notification() {
        PqNotification notification = new PqNotification(7, utf8("ch"), utf8(""));
        assertEquals(7, notification.backendPid());
        assertEquals("ch", notification.channel());
        assertEquals("", notification.payload());
        assertEquals("PqNotification[7, ch, ]", notification.toString());
    }

    private static byte[] utf8(String text) {
        return text.getBytes(StandardCharsets.UTF_8);
    }
}
