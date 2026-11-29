package org.stuntgres.xa;

import java.sql.SQLException;
import javax.sql.XAConnection;
import javax.sql.XADataSource;
import org.stuntgres.core.BaseConnection;
import org.stuntgres.ds.common.BaseDataSource;

/**
 * A Stuntgres data source that creates an {@link XAConnection} for each request
 * (JDBC-FEATURES 10.4).
 */
public class PGXADataSource extends BaseDataSource implements XADataSource {
    private static final long serialVersionUID = 1L;

    /** {@inheritDoc} */
    @Override
    public XAConnection getXAConnection() throws SQLException {
        return getXAConnection(getUser(), getPassword());
    }

    /** {@inheritDoc} */
    @Override
    public XAConnection getXAConnection(String user, String password) throws SQLException {
        return new PGXAConnection((BaseConnection) getConnection(user, password));
    }

    /**
     * Returns the description of this data source.
     *
     * @return the description
     */
    @Override
    public String getDescription() {
        return "XA-enabled DataSource from stuntgres JDBC Driver";
    }
}