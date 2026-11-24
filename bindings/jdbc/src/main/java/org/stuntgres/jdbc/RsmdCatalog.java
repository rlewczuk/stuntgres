package org.stuntgres.jdbc;

/** Owned by RSMD-02-CATALOG. */
abstract class RsmdCatalog extends RsmdBasic {
    RsmdCatalog(PgConnection connection, ResultData data) {
        super(connection, data);
    }
}
