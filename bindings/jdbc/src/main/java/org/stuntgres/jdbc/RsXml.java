package org.stuntgres.jdbc;

/** Owned by XML-03-JDBC. */
abstract class RsXml extends RsLobs {
    RsXml(StmtCore statement, PgConnection connection, ResultData data, int type,
            int concurrency, int holdability, int maxRows, int maxFieldSize) {
        super(statement, connection, data, type, concurrency, holdability, maxRows, maxFieldSize);
    }
}
