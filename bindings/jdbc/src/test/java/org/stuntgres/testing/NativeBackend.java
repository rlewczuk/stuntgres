package org.stuntgres.testing;

import java.util.Locale;
import java.util.concurrent.atomic.AtomicInteger;
import org.stuntgres.pq.PqCluster;
import org.stuntgres.pq.PqException;

/**
 * Native mode: libspq in this process. A test class gets a cluster of its own (a host
 * name nobody else uses), which is dropped when the class ends.
 */
final class NativeBackend implements Backend {
    private static final String PORT = "5432";
    private final AtomicInteger counter = new AtomicInteger();

    NativeBackend() {
    }

    @Override
    public TestDatabase acquire() {
        String cluster = String.format(Locale.ROOT, "c%05d", counter.incrementAndGet());
        return new TestDatabase(Mode.NATIVE, cluster, Integer.parseInt(PORT), "test",
            "stuntgres", "stuntgres");
    }

    @Override
    public void release(TestDatabase database) throws PqException {
        PqCluster.drop(database.host(), PORT);
    }

    @Override
    public void close() {
        // Clusters are dropped one by one; nothing is left to stop.
    }
}
