package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.Properties;
import org.junit.jupiter.api.Test;

@UnitTest
class SkeletonTest {
    @Test
    void versionResourceIsFiltered() throws Exception {
        Properties version = new Properties();
        try (InputStream resource = SkeletonTest.class.getResourceAsStream(
                "/org/stuntgres/version.properties")) {
            assertNotNull(resource);
            version.load(resource);
        }
        assertEquals("0.1.0", version.getProperty("version"));
    }

    @Test
    void modeIsPassed() {
        assertEquals("unit", System.getProperty("stuntgres.test.mode"));
        assertEquals(Mode.UNIT, Mode.current());
    }

    @Test
    void testsRunOnTheJdkTheMakefileChose() throws Exception {
        assertEquals(Paths.get(System.getProperty("stuntgres.jdk.home")).toRealPath(),
            Paths.get(System.getProperty("java.home")).toRealPath());
        assertTrue(Runtime.version().feature() >= 17);
    }

    @Test
    void buildDirectoryIsPassed() {
        assertTrue(System.getProperty("stuntgres.test.builddir")
            .endsWith("/bindings/jdbc/target"));
        Path repository = Paths.get(System.getProperty("stuntgres.test.reporoot"));
        assertTrue(Files.isDirectory(repository));
        assertTrue(Files.isRegularFile(repository.resolve("go.mod")));
    }
}
