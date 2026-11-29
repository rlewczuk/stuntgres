package org.stuntgres;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.HashSet;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

/** Names and URLs of {@link IsolatedCluster}, without loading a native library. */
@UnitTest
class IsolatedClusterNameTest {
    @Test
    void defaultPrefix() {
        IsolatedCluster cluster = IsolatedCluster.create();
        assertTrue(cluster.name().matches("test-[0-9]+-[0-9]+-[0-9a-f]{8}"), cluster.name());
        assertEquals(5432, cluster.port());
    }

    @Test
    void explicitPrefix() {
        IsolatedCluster cluster = IsolatedCluster.create("orders");
        assertTrue(cluster.name().matches("orders-[0-9]+-[0-9]+-[0-9a-f]{8}"),
                cluster.name());
    }

    @Test
    void thousandNamesDistinct() {
        Set<String> names = new HashSet<>();
        for (int i = 0; i < 1000; i++) {
            names.add(IsolatedCluster.create().name());
        }
        assertEquals(1000, names.size());
    }

    @Test
    void validBoundaryPrefixes() {
        assertTrue(IsolatedCluster.create("a").name().startsWith("a-"));
        String longest = "a".repeat(32);
        assertTrue(IsolatedCluster.create(longest).name().startsWith(longest + "-"));
    }

    @Test
    void invalidPrefixes() {
        assertThrows(IllegalArgumentException.class, () -> IsolatedCluster.create(null));
        assertThrows(IllegalArgumentException.class, () -> IsolatedCluster.create(""));
        assertThrows(IllegalArgumentException.class, () -> IsolatedCluster.create("Orders"));
        assertThrows(IllegalArgumentException.class, () -> IsolatedCluster.create("1x"));
        assertThrows(IllegalArgumentException.class,
                () -> IsolatedCluster.create("a".repeat(33)));
    }

    @Test
    void urls() {
        IsolatedCluster cluster = IsolatedCluster.create();
        assertEquals(5432, cluster.port());
        assertEquals("jdbc:stuntgres://" + cluster.name() + ":5432/test", cluster.url());
        assertEquals("jdbc:stuntgres://" + cluster.name() + ":5432/db", cluster.url("db"));
    }
}