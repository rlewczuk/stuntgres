#include "spq_int.h"
#include "_cgo_export.h"

int
spq_exec_begin(SPGconn *conn)
{
	int			would_block = 0;
	int			ready;

	if (!spq_conn_usable(conn))
		return 0;
	do
		ready = spqgo_exec_start(conn->handle, conn, &would_block);
	while (spq_wait_again(conn, would_block));
	return ready;
}

SPGresult *
spq_exec_finish_sent(SPGconn *conn, int sent)
{
	int			would_block = 0;
	SPGresult  *res;

	if (!sent)
		return NULL;
	do
		res = spqgo_exec_finish(conn->handle, conn, &would_block);
	while (spq_wait_again(conn, would_block));
	return res;
}

SPGresult *
SPQexec(SPGconn *conn, const char *query)
{
	if (!spq_exec_begin(conn))
		return NULL;
	return spq_exec_finish_sent(conn, spqgo_send_query(conn->handle, (char *) query));
}
