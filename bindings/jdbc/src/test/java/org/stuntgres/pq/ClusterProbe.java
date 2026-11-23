package org.stuntgres.pq;

/** Ordinary, agent-free cluster observations in a fresh child JVM. */
public final class ClusterProbe {
    private ClusterProbe() {
    }

    /** Prints the version and one drop outcome per supplied cluster name. */
    public static void main(String[] arguments) {
        try {
            System.out.println("version=" + PqCluster.version());
        } catch (PqException error) {
            System.out.println("version failed kind=" + error.kind()
                + " message=" + error.getMessage());
        }
        for (String host : arguments) {
            try {
                PqCluster.drop(host, "5432");
                System.out.println("dropped " + host);
            } catch (PqException error) {
                System.out.println("drop failed kind=" + error.kind()
                    + " message=" + error.getMessage());
            }
        }
    }
}
