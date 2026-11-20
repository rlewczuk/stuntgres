package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

@UnitTest
class WaitsTest {
    @Test
    void returnsWhenTheConditionHolds() {
        Waits.until(1000, "x", () -> true);
    }

    @Test
    void pollsUntilTheConditionHolds() {
        AtomicInteger calls = new AtomicInteger();
        Waits.until(5000, "five calls", () -> calls.incrementAndGet() == 5);
        assertEquals(5, calls.get());
    }

    @Test
    void failsWithTheNameOfTheCondition() {
        AssertionError failure = assertThrows(AssertionError.class,
            () -> Waits.until(50, "the flag", () -> false));
        assertEquals("timed out after 50 ms waiting for the flag", failure.getMessage());
    }
}
