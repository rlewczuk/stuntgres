package org.stuntgres.testing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Test;
import org.stuntgres.pq.Feature;

@UnitTest
class GateConditionTest {
    @Test
    @Modes(Mode.UNIT)
    void runsInAListedMode() {
        assertEquals(Mode.UNIT, Mode.current());
    }

    @Test
    @Modes({Mode.ORACLE, Mode.NATIVE})
    void isSkippedInAnotherMode() {
        fail("a test gated to oracle and native mode ran in unit mode");
    }

    @Test
    @RequiresFeature(Feature.CLOSE_PREPARED)
    void aFeatureGateSkipsWithoutALibrary() {
        fail("a feature-gated test ran in unit mode, where no target library is loaded");
    }
}
