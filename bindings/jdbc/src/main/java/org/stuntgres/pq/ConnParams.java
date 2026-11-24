package org.stuntgres.pq;

/** Parameterized execution; implemented by JDBC-PQ-06B-PARAMS. */
public abstract class ConnParams extends ConnExec {
    ConnParams(long handle) {
        super(handle);
    }
}
