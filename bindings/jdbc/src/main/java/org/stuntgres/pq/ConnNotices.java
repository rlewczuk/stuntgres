package org.stuntgres.pq;

/** Notices the server sent; implemented by JDBC-PQ-08-NOTICES. */
public abstract class ConnNotices extends ConnSession {
    ConnNotices(long handle) {
        super(handle);
    }
}
