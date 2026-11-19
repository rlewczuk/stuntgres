#include "spq_int.h"
#include "_cgo_export.h"

int
spq_exec_start(SPGconn *conn)
{
	for (;;)
	{
		int			would_block = 0;
		int			ready = spqgo_exec_start(conn->handle, conn, &would_block);

		spq_deliver_notices(conn);
		if (!would_block)
			return ready;
		if (!spq_wait_readable(conn))
			return 0;
	}
}

SPGresult *
spq_exec_finish(SPGconn *conn)
{
	for (;;)
	{
		int			would_block = 0;
		SPGresult  *res = spqgo_exec_finish(conn->handle, conn, &would_block);

		spq_deliver_notices(conn);
		if (!would_block)
			return res;
		if (!spq_wait_readable(conn))
			return NULL;
	}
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
