#include "spq_int.h"
#include "_cgo_export.h"

int
SPQsendQueryParams(SPGconn *conn, const char *command, int nParams,
                   const SPQOid *paramTypes, const char *const *paramValues,
                   const int *paramLengths, const int *paramFormats, int resultFormat)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_query_params(conn->handle, (char *) command, nParams,
								   (SPQOid *) paramTypes, (char **) paramValues,
								   (int *) paramLengths, (int *) paramFormats, resultFormat);
}

int
SPQsendPrepare(SPGconn *conn, const char *stmtName, const char *query,
               int nParams, const SPQOid *paramTypes)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_prepare(conn->handle, (char *) stmtName, (char *) query,
							 nParams, (SPQOid *) paramTypes);
}

int
SPQsendQueryPrepared(SPGconn *conn, const char *stmtName, int nParams,
                     const char *const *paramValues, const int *paramLengths,
                     const int *paramFormats, int resultFormat)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_query_prepared(conn->handle, (char *) stmtName, nParams,
									 (char **) paramValues, (int *) paramLengths,
									 (int *) paramFormats, resultFormat);
}

int
SPQsendDescribePrepared(SPGconn *conn, const char *stmt)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_describe(conn->handle, 'S', (char *) stmt);
}

int
SPQsendDescribePortal(SPGconn *conn, const char *portal)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_describe(conn->handle, 'P', (char *) portal);
}

int
SPQsendClosePrepared(SPGconn *conn, const char *stmt)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_close(conn->handle, 'S', (char *) stmt);
}

int
SPQsendClosePortal(SPGconn *conn, const char *portal)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_close(conn->handle, 'P', (char *) portal);
}

SPGresult *
SPQexecParams(SPGconn *conn, const char *command, int nParams,
              const SPQOid *paramTypes, const char *const *paramValues,
              const int *paramLengths, const int *paramFormats, int resultFormat)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_query_params(conn->handle, (char *) command, nParams,
									(SPQOid *) paramTypes, (char **) paramValues,
									(int *) paramLengths, (int *) paramFormats, resultFormat))
		return NULL;
	return spq_exec_finish(conn);
}

SPGresult *
SPQprepare(SPGconn *conn, const char *stmtName, const char *query,
           int nParams, const SPQOid *paramTypes)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_prepare(conn->handle, (char *) stmtName, (char *) query,
							  nParams, (SPQOid *) paramTypes))
		return NULL;
	return spq_exec_finish(conn);
}

SPGresult *
SPQexecPrepared(SPGconn *conn, const char *stmtName, int nParams,
                const char *const *paramValues, const int *paramLengths,
                const int *paramFormats, int resultFormat)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_query_prepared(conn->handle, (char *) stmtName, nParams,
									  (char **) paramValues, (int *) paramLengths,
									  (int *) paramFormats, resultFormat))
		return NULL;
	return spq_exec_finish(conn);
}

SPGresult *
SPQdescribePrepared(SPGconn *conn, const char *stmt)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_describe(conn->handle, 'S', (char *) stmt))
		return NULL;
	return spq_exec_finish(conn);
}

SPGresult *
SPQdescribePortal(SPGconn *conn, const char *portal)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_describe(conn->handle, 'P', (char *) portal))
		return NULL;
	return spq_exec_finish(conn);
}

SPGresult *
SPQclosePrepared(SPGconn *conn, const char *stmt)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_close(conn->handle, 'S', (char *) stmt))
		return NULL;
	return spq_exec_finish(conn);
}

SPGresult *
SPQclosePortal(SPGconn *conn, const char *portal)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_close(conn->handle, 'P', (char *) portal))
		return NULL;
	return spq_exec_finish(conn);
}
