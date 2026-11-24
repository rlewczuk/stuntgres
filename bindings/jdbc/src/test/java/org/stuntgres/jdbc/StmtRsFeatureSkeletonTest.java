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
        assertChain(PgPreparedStatement.class, List.of(
                "org.stuntgres.jdbc.PsFeatures",
                "org.stuntgres.jdbc.PsXml",
                "org.stuntgres.jdbc.PsLobs"), PsMetaData.class);
    }

    @Test
    void resultSetChain() {
        assertChain(PgResultSet.class, List.of(
                "org.stuntgres.jdbc.RsFeatures",
                "org.stuntgres.jdbc.RsUpdInsert",
                "org.stuntgres.jdbc.RsUpdRows",
                "org.stuntgres.jdbc.RsUpdValues",
                "org.stuntgres.jdbc.RsUpdatable",
                "org.stuntgres.jdbc.RsRefCursor",
                "org.stuntgres.jdbc.RsXml",
                "org.stuntgres.jdbc.RsLobs"), RsReadOnlyUpdates.class);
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
