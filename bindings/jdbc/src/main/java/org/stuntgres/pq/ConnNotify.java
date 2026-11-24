package org.stuntgres.pq;

/** Notifications; implemented by JDBC-PQ-10-NOTIFY. */
public abstract class ConnNotify extends ConnPrepared {
    ConnNotify(long handle) {
        super(handle);
    }
}
