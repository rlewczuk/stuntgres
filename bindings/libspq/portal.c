#include "spq_int.h"
#include "_cgo_export.h"

int
SPQXsendBindPortal(SPGconn *conn, const char *portalName, const char *stmtName,
                   int nParams, const char *const *paramValues,
                   const int *paramLengths, const int *paramFormats, int resultFormat)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_bind_portal(conn->handle, (char *) portalName, (char *) stmtName,
								 nParams, (char **) paramValues, (int *) paramLengths,
								 (int *) paramFormats, resultFormat);
}

int
SPQXsendExecutePortal(SPGconn *conn, const char *portalName, int maxRows)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_execute_portal(conn->handle, (char *) portalName, maxRows);
}

SPGresult *
SPQXbindPortal(SPGconn *conn, const char *portalName, const char *stmtName,
               int nParams, const char *const *paramValues,
               const int *paramLengths, const int *paramFormats, int resultFormat)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_bind_portal(conn->handle, (char *) portalName, (char *) stmtName,
								  nParams, (char **) paramValues, (int *) paramLengths,
								  (int *) paramFormats, resultFormat))
		return NULL;
	return spq_exec_finish(conn);
}

SPGresult *
SPQXexecutePortal(SPGconn *conn, const char *portalName, int maxRows)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_execute_portal(conn->handle, (char *) portalName, maxRows))
		return NULL;
	return spq_exec_finish(conn);
}

int
SPQXresultSuspended(const SPGresult *res)
{
	return res ? res->suspended : 0;
}
