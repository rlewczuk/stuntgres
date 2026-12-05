package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class StatementChainTest {
    @Test
    void chainOrder() {
        List<Class<?>> expected = List.of(StmtFeatures.class, StmtExtensions.class, StmtKeys.class,
                StmtBatch.class, StmtCancel.class, StmtLimits.class, StmtResults.class,
                StmtExecute.class, StmtRun.class, StmtCore.class, Object.class);
        Class<?> current = PgStatement.class;
        for (Class<?> parent : expected) {
            assertEquals(parent, current.getSuperclass());
            current = parent;
        }
    }
}
