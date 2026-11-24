package org.stuntgres.pq;

/** The COPY sub-protocol; implemented by JDBC-PQ-11-COPY. */
public abstract class ConnCopy extends ConnNotify {
    ConnCopy(long handle) {
        super(handle);
    }
}
