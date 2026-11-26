package org.stuntgres.jdbc;

/** Rows or an update count, with the result set filled in at first handout. */
final class StmtResult {
    final ResultData rows;
    final long count;
    PgResultSet resultSet;

    StmtResult(ResultData rows) {
        this.rows = rows;
        this.count = -1;
    }

    StmtResult(long count) {
        this.rows = null;
        this.count = count;
    }
}
