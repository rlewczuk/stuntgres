package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.io.IOException;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

@UnitTest
class ChildJvmTest {
    @Test
    void runsAMainClassInAFreshJvm() throws IOException {
        ChildJvm.Outcome outcome = ChildJvm.run(EchoProbe.class, Map.of("echo.value", "v1"),
            List.of(), "a", "b c");
        assertEquals(3, outcome.exitCode());
        assertEquals("prop=v1\na\nb c\nerr\n", outcome.output());
    }

    @Test
    void childIsAnotherProcess() throws IOException {
        ChildJvm.Outcome outcome = ChildJvm.run(EchoProbe.class, Map.of(), List.of(), "pid");
        long childPid = Long.parseLong(outcome.output().split("\n")[1]);
        assertNotEquals(ProcessHandle.current().pid(), childPid);
    }
}
