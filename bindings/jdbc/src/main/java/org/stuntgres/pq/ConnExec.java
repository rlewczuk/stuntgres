package org.stuntgres.pq;

/** Simple execution; implemented by JDBC-PQ-06A-EXEC. */
public abstract class ConnExec extends ConnNotices {
    ConnExec(long handle) {
        super(handle);
    }
}
