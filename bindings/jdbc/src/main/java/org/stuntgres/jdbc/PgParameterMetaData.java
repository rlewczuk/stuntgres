package org.stuntgres.jdbc;

import java.sql.ParameterMetaData;
import java.sql.SQLException;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeTable;

/** Metadata about the parameters of a prepared statement (design section 9.3). */
public class PgParameterMetaData implements ParameterMetaData {
    private final PgConnection connection;
    private final int[] oids;

    /**
     * Creates parameter metadata over the described parameter type OIDs.
     *
     * @param connection the connection whose catalog resolves the types
     * @param oids the parameter type OIDs, in parameter order
     */
    public PgParameterMetaData(PgConnection connection, int[] oids) {
        this.connection = connection;
        this.oids = oids.clone();
    }

    @Override
    public int getParameterCount() {
        return oids.length;
    }

    @Override
    public int isNullable(int param) throws SQLException {
        checkParameterIndex(param);
        return parameterNullableUnknown;
    }

    @Override
    public boolean isSigned(int param) throws SQLException {
        checkParameterIndex(param);
        return TypeTable.isSigned(oids[param - 1]);
    }

    @Override
    public int getPrecision(int param) throws SQLException {
        checkParameterIndex(param);
        return 0;
    }

    @Override
    public int getScale(int param) throws SQLException {
        checkParameterIndex(param);
        return 0;
    }

    @Override
    public int getParameterType(int param) throws SQLException {
        return type(param).sqlType();
    }

    @Override
    public String getParameterTypeName(int param) throws SQLException {
        return type(param).name();
    }

    @Override
    public String getParameterClassName(int param) throws SQLException {
        return type(param).className();
    }

    @Override
    public int getParameterMode(int param) throws SQLException {
        checkParameterIndex(param);
        return parameterModeIn;
    }

    @Override
    public <T> T unwrap(Class<T> iface) throws SQLException {
        if (iface.isInstance(this)) {
            return iface.cast(this);
        }
        throw Errors.cannotUnwrap(iface);
    }

    @Override
    public boolean isWrapperFor(Class<?> iface) throws SQLException {
        return iface.isInstance(this);
    }

    private void checkParameterIndex(int param) throws SQLException {
        if (param < 1 || param > oids.length) {
            throw Errors.parameterIndex(param, oids.length);
        }
    }

    private PgType type(int param) throws SQLException {
        checkParameterIndex(param);
        int oid = oids[param - 1];
        connection.lock.lock();
        try {
            return TypeTable.find(oid, connection.typeLookup());
        } finally {
            connection.lock.unlock();
        }
    }
}