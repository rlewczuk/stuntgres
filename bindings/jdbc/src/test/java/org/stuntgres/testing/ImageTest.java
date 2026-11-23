package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

@UnitTest
class ImageTest {
    @Test
    void imageMatchesTheGoFixture() throws Exception {
        String image = Files.readAllLines(Path.of(
            Props.require("stuntgres.test.basedir"), "tools/oracle-image.txt")).get(0);
        String fixture = Files.readAllLines(Path.of(
            Props.require("stuntgres.test.reporoot"), "reference/fixture/fixture.go"))
            .stream().filter(line -> line.startsWith("const referenceImage = "))
            .findFirst().orElseThrow().split("\"")[1];
        assertEquals(fixture, image);
        assertEquals("postgres:18.6-bookworm@sha256:"
            + "afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c", image);
    }
}
