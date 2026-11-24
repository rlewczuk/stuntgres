package org.stuntgres.pq;

/** Escaping and the client encoding; implemented by JDBC-PQ-12-ESCAPE. */
public abstract class ConnEscape extends ConnCopy {
    ConnEscape(long handle) {
        super(handle);
    }
}
