package org.stuntgres.ds;

import java.io.Serializable;
import java.sql.SQLException;
import javax.sql.ConnectionPoolDataSource;
import javax.sql.PooledConnection;
import org.stuntgres.ds.common.BaseDataSource;

/**
 * A Stuntgres data source that creates a {@link PooledConnection} for each request
 * (JDBC-FEATURES 9.2).
 */
public class PGConnectionPoolDataSource extends BaseDataSource
        implements ConnectionPoolDataSource, Serializable {
    private static final long serialVersionUID = 1L;

    private boolean defaultAutoCommit = true;

    /** {@inheritDoc} */
    @Override
    public String getDescription() {
        return "ConnectionPoolDataSource from stuntgres JDBC Driver";
    }

    /** {@inheritDoc} */
    @Override
    public PooledConnection getPooledConnection() throws SQLException {
        return new PGPooledConnection(getConnection(), defaultAutoCommit);
    }

    /** {@inheritDoc} */
    @Override
    public PooledConnection getPooledConnection(String user, String password)
            throws SQLException {
        return new PGPooledConnection(getConnection(user, password), defaultAutoCommit);
    }

    /**
     * Returns the autocommit value a new pooled handle receives.
     *
     * @return {@code true} when a new handle defaults to autocommit
     */
    public boolean isDefaultAutoCommit() {
        return defaultAutoCommit;
    }

    /**
     * Sets the autocommit value a new pooled handle receives.
     *
     * @param defaultAutoCommit the autocommit value for new handles
     */
    public void setDefaultAutoCommit(boolean defaultAutoCommit) {
        this.defaultAutoCommit = defaultAutoCommit;
    }
}