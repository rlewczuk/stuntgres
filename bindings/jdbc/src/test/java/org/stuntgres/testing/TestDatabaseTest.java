package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

@UnitTest
class TestDatabaseTest {
    @Test
    void conninfo() {
        TestDatabase database =
            new TestDatabase(Mode.ORACLE, "127.0.0.1", 5433, "t00001", "u", "p'w");

        assertEquals("host='127.0.0.1' port='5433' dbname='t00001' user='u'"
            + " password='p\\'w' sslmode='disable'", database.conninfo());
    }

    @Test
    void conninfoIsNotAvailableInReferenceMode() {
        TestDatabase database =
            new TestDatabase(Mode.REFERENCE, "127.0.0.1", 5433, "t00001", "u", "p'w");

        IllegalStateException error =
            assertThrows(IllegalStateException.class, database::conninfo);
        assertEquals("no libpq connection in reference mode", error.getMessage());
    }

    @Test
    void jdbcUrl() {
        assertEquals("jdbc:postgresql://127.0.0.1:5433/t00001",
            new TestDatabase(Mode.REFERENCE, "127.0.0.1", 5433, "t00001", "u", "p'w")
                .jdbcUrl());
        assertEquals("jdbc:stuntgres://127.0.0.1:5433/t00001",
            new TestDatabase(Mode.ORACLE, "127.0.0.1", 5433, "t00001", "u", "p'w")
                .jdbcUrl());
        assertEquals("jdbc:stuntgres://127.0.0.1:5433/t00001",
            new TestDatabase(Mode.SERVER, "127.0.0.1", 5433, "t00001", "u", "p'w")
                .jdbcUrl());
        assertEquals("jdbc:stuntgres://c00001:5432/test",
            new TestDatabase(Mode.NATIVE, "c00001", 5432, "test", "stuntgres", "stuntgres")
                .jdbcUrl());
    }

    @Test
    void accessors() {
        TestDatabase database =
            new TestDatabase(Mode.ORACLE, "127.0.0.1", 5433, "t00001", "u", "p'w");

        assertEquals(Mode.ORACLE, database.mode());
        assertEquals("127.0.0.1", database.host());
        assertEquals(5433, database.port());
        assertEquals("t00001", database.name());
        assertEquals("u", database.user());
        assertEquals("p'w", database.password());
    }

    @Test
    void requiredProperty() {
        IllegalStateException error = assertThrows(IllegalStateException.class,
            () -> Props.require("stuntgres.test.no.such.property"));
        assertTrue(error.getMessage()
            .startsWith("system property stuntgres.test.no.such.property is not set"));
        assertEquals("unit", Props.require("stuntgres.test.mode"));
    }
}
