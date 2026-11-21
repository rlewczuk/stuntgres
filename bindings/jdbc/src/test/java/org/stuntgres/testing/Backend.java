package org.stuntgres.testing;

/** Hands out isolated database state for the mode of the run. */
interface Backend extends AutoCloseable {
    /**
     * Creates database state no other test class sees.
     *
     * @return the facts to connect to it
     * @throws Exception when the backend cannot provide it
     */
    TestDatabase acquire() throws Exception;

    /**
     * Removes what {@link #acquire()} created.
     *
     * @param database a value {@code acquire} returned
     * @throws Exception when removal fails
     */
    void release(TestDatabase database) throws Exception;

    /** Stops the backend. Never throws; may be called twice. */
    @Override
    void close();
}
