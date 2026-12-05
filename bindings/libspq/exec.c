#include "spq_int.h"
#include "_cgo_export.h"

int
spq_exec_start(SPGconn *conn)
{
	int			would_block = 0;
	int			ready;

	do
		ready = spqgo_exec_start(conn->handle, conn, &would_block);
	while (spq_wait_again(conn, would_block));
	return ready;
}

SPGresult *
spq_exec_finish(SPGconn *conn)
{
	int			would_block = 0;
	SPGresult  *res;

	do
		res = spqgo_exec_finish(conn->handle, conn, &would_block);
	while (spq_wait_again(conn, would_block));
	return res;
}

SPGresult *
SPQexec(SPGconn *conn, const char *query)
{
	if (!spq_conn_usable(conn))
		return NULL;
	if (!spq_exec_start(conn))
		return NULL;
	if (!spqgo_send_query(conn->handle, (char *) query))
		return NULL;
	return spq_exec_finish(conn);
}
