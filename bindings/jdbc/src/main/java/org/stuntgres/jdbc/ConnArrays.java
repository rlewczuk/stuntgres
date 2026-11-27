package org.stuntgres.jdbc;

import java.sql.Array;
import java.sql.SQLException;
import java.util.Properties;
import org.stuntgres.core.ArrayFormat;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeTable;
import org.stuntgres.util.PSQLException;
import org.stuntgres.util.PSQLState;

/** Creates the connection's text-backed JDBC arrays. */
abstract class ConnArrays extends ConnValid {
    ConnArrays(Properties info, String url) throws SQLException {
        super(info, url);
    }

    final PgArray makeArray(int oid, String text) {
        return new PgArray((PgConnection) this, oid, text);
    }

    @Override
    public Array createArrayOf(String typeName, Object[] elements) throws SQLException {
        return arrayOf(typeName, elements);
    }

    final Array arrayOf(String typeName, Object elements) throws SQLException {
        lock.lock();
        try {
            checkOpen();
            int oid = TypeTable.arrayOidByElementName(typeName, typeLookup());
            if (oid == 0) {
                throw unknownArrayType(typeName);
            }
            if (elements == null) {
                return makeArray(oid, null);
            }
            PgType type = TypeTable.find(oid, typeLookup());
            if (type == null) {
                throw unknownArrayType(typeName);
            }
            return makeArray(oid, ArrayFormat.format(elements, type.delimiter()));
        } finally {
            lock.unlock();
        }
    }

    private static PSQLException unknownArrayType(String name) {
        return new PSQLException("No array type was found for the type name " + name + ".",
                PSQLState.INVALID_NAME);
    }
}
