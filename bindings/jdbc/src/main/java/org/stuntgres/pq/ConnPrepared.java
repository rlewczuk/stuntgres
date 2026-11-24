package org.stuntgres.pq;

/** Prepared statements; implemented by JDBC-PQ-07-PREPARED. */
public abstract class ConnPrepared extends ConnParams {
    ConnPrepared(long handle) {
        super(handle);
    }
}
