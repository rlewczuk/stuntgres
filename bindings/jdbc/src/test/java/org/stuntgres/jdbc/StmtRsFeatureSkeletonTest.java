package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertSame;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

@UnitTest
class StmtRsFeatureSkeletonTest {
    @Test
    void preparedChain() {
        assertChain(PgPreparedStatement.class, List.of(), PsMetaData.class);
    }

    @Test
    void resultSetChain() {
        assertChain(PgResultSet.class, List.of("org.stuntgres.jdbc.RsUpdatable"),
                RsObjectGetters.class);
    }

    private static void assertChain(Class<?> leaf, List<String> expectedNames, Class<?> anchor) {
        Class<?> parent = leaf.getSuperclass();
        for (String expectedName : expectedNames) {
            assertNotNull(parent, expectedName);
            assertEquals(expectedName, parent.getName());
            parent = parent.getSuperclass();
        }
        assertSame(anchor, parent);
    }
}
