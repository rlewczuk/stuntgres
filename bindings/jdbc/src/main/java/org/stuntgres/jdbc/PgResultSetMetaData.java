package org.stuntgres.jdbc;

import java.sql.ResultSetMetaData;
import org.stuntgres.PGResultSetMetaData;

/** Stuntgres implementation of JDBC result-set metadata. */
public final class PgResultSetMetaData extends RsmdCatalog
        implements ResultSetMetaData, PGResultSetMetaData {
    PgResultSetMetaData(PgConnection connection, ResultData data) {
        super(connection, data);
    }
}
