/*
 * Source written with libpq names compiles against libspq through
 * libspq-compat.h.
 */
#include "libspq-compat.h"

#ifndef LIBPQ_HAS_CHUNK_MODE
#error "libspq-compat.h must define LIBPQ_HAS_CHUNK_MODE"
#endif

int
spq_syntax_compat(PGconn *conn)
{
	PGresult   *res = PQexec(conn, "SELECT 1");
	int			ok;

	ok = PQstatus(conn) == CONNECTION_OK &&
		PQresultStatus(res) == PGRES_TUPLES_OK &&
		PQftype(res, 0) != InvalidOid;
	PQclear(res);
	return ok;
}
