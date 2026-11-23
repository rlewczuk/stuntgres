package org.stuntgres.pq;

/** The libspq extensions that need no connection; a real libpq has none of them. */
public final class PqCluster {
    private PqCluster() {
    }

    /**
     * Returns the version of libspq.
     *
     * @return for example {@code "0.1.0"}
     * @throws PqException kind UNSUPPORTED when the loaded library is not libspq
     */
    public static String version() throws PqException {
        NativeLoader.ensureLoaded();
        PqLibrary.require(Feature.EXT_VERSION);
        byte[] text = PqLibrary.checkedRequired(version0());
        return PqText.decode(text, 0, text.length);
    }

    /**
     * Forgets a cluster with everything in it.
     *
     * @param host the cluster name
     * @param port the port part of the cluster name
     * @throws PqException kind CALL_FAILED with the library's message, for example
     *         while the cluster has open connections
     */
    public static void drop(String host, String port) throws PqException {
        NativeLoader.ensureLoaded();
        PqLibrary.require(Feature.EXT_CLUSTER_DROP);
        byte[] error = (byte[]) PqLibrary.checkedNullable(
            clusterDrop0(PqText.cstring(host, "the host"), PqText.cstring(port, "the port")),
            PqCluster.class);
        if (error != null) {
            throw new PqException(PqException.CALL_FAILED,
                "dropping the cluster failed: " + PqText.decode(error, 0, error.length));
        }
    }

    private static native byte[] version0() throws PqException;

    private static native Object clusterDrop0(byte[] host, byte[] port) throws PqException;
}
