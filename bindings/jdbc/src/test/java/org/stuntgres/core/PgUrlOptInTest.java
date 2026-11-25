package org.stuntgres.core;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.io.IOException;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.ChildJvm;
import org.stuntgres.testing.UnitTest;

@UnitTest
class PgUrlOptInTest {
    @Test
    void defaultOff() throws IOException {
        run("defaultOff", null);
    }

    @Test
    void optIn() throws IOException {
        run("optIn", "true");
    }

    @Test
    void otherValues() throws IOException {
        run("otherValuesOff", "yes");
        run("otherValuesOff", "1");
        run("otherValuesOn", "TRUE");
    }

    @Test
    void stuntgresUrlsUnaffected() throws IOException {
        run("stuntgresUrlsUnaffected", null);
        run("stuntgresUrlsUnaffected", "true");
    }

    @Test
    void bothDrivers() throws IOException {
        run("bothDrivers", "true");
    }

    private static void run(String scenario, String value) throws IOException {
        ChildJvm.Outcome child = value == null
                ? ChildJvm.run(PgUrlProbe.class, Map.of(), List.of(), scenario)
                : ChildJvm.run(PgUrlProbe.class, Map.of(PgUrlProbe.PROPERTY, value), List.of(),
                        scenario, value);
        assertEquals(0, child.exitCode(), child::output);
    }
}
