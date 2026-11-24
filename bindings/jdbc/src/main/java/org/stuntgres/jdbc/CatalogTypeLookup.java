package org.stuntgres.jdbc;

import java.sql.SQLException;
import org.stuntgres.core.PgType;
import org.stuntgres.core.TypeLookup;

/** Owned by TYPE-04-LOOKUP. */
final class CatalogTypeLookup implements TypeLookup {
    CatalogTypeLookup(ConnOwnSql connection) {
    }

    /** {@inheritDoc} */
    @Override
    public PgType byOid(int oid) throws SQLException {
        throw Errors.notImplemented(CatalogTypeLookup.class, "byOid(int)");
    }

    /** {@inheritDoc} */
    @Override
    public int oidByName(String name) throws SQLException {
        throw Errors.notImplemented(CatalogTypeLookup.class, "oidByName(String)");
    }

    /** {@inheritDoc} */
    @Override
    public int arrayOidByElementName(String elementName) throws SQLException {
        throw Errors.notImplemented(CatalogTypeLookup.class, "arrayOidByElementName(String)");
    }
}
