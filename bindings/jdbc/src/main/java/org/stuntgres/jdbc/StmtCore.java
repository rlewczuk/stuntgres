package org.stuntgres.jdbc;

/** Owned by STMT-01A-STATE. */
abstract class StmtCore extends StatementRoot {
    StmtCore(PgConnection connection, int type, int concurrency, int holdability) {
        super();
    }
}
