#include "spq_int.h"
#include "_cgo_export.h"

SPGconn *
SPQconnectdbParams(const char *const *keywords, const char *const *values,
                   int expand_dbname)
{
	SPGconn    *conn = spq_conn_alloc();

	if (conn == NULL)
		return NULL;
	if (spq_in_child())
		return conn;
	spqgo_connect_params(conn, (char **) keywords, (char **) values, expand_dbname, 0);
	spq_deliver_notices(conn);
	return conn;
}

SPGconn *
SPQconnectStartParams(const char *const *keywords, const char *const *values,
                      int expand_dbname)
{
	SPGconn    *conn = spq_conn_alloc();

	if (conn == NULL)
		return NULL;
	if (spq_in_child())
		return conn;
	spqgo_connect_params(conn, (char **) keywords, (char **) values, expand_dbname, 1);
	spq_deliver_notices(conn);
	return conn;
}

SPGconn *
SPQconnectStart(const char *conninfo)
{
	SPGconn    *conn = spq_conn_alloc();

	if (conn == NULL)
		return NULL;
	if (spq_in_child())
		return conn;
	spqgo_connect_start(conn, (char *) (conninfo != NULL ? conninfo : ""));
	spq_deliver_notices(conn);
	return conn;
}

SPQPostgresPollingStatusType
SPQconnectPoll(SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return SPGRES_POLLING_FAILED;
	return (SPQPostgresPollingStatusType) spqgo_connect_poll(conn->handle);
}

void
SPQreset(SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return;
	spqgo_reset(conn->handle, conn);
	spq_deliver_notices(conn);
}

SPGPing
SPQping(const char *conninfo)
{
	if (spq_in_child())
		return SPQPING_NO_ATTEMPT;
	return (SPGPing) spqgo_ping((char *) (conninfo != NULL ? conninfo : ""));
}

SPGPing
SPQpingParams(const char *const *keywords, const char *const *values,
              int expand_dbname)
{
	if (spq_in_child())
		return SPQPING_NO_ATTEMPT;
	return (SPGPing) spqgo_ping_params((char **) keywords, (char **) values, expand_dbname);
}
