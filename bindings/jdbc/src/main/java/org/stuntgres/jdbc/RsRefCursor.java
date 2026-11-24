package org.stuntgres.jdbc;

/** Owned by CALL-05-REFCURSOR. */
abstract class RsRefCursor extends RsXml {
    RsRefCursor(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
