package org.stuntgres.ds;

import java.io.Serializable;
import java.sql.SQLException;
import javax.sql.DataSource;
import org.stuntgres.ds.common.BaseDataSource;

/** A Stuntgres data source that opens a new JDBC connection on every request. */
public class PGSimpleDataSource extends BaseDataSource implements DataSource, Serializable {
    private static final long serialVersionUID = 1L;

    /** {@inheritDoc} */
    @Override
    public String getDescription() {
        return "Non-Pooling DataSource from stuntgres JDBC Driver";
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) {
        return iface.isInstance(this);
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        if (iface.isInstance(this)) {
            return iface.cast(this);
        }
        throw new SQLException("Cannot unwrap to " + iface.getName());
    }
}
