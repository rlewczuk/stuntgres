#include "spq_int.h"
#include "_cgo_export.h"

int
SPQconsumeInput(SPGconn *conn)
{
	int rc;

	if (!spq_conn_usable(conn))
		return 0;
	rc = spqgo_consume_input(conn->handle, conn);
	spq_deliver_notices(conn);
	return rc;
}

int
SPQisBusy(SPGconn *conn)
{
	int rc;

	if (!spq_conn_usable(conn))
		return 0;
	rc = spqgo_is_busy(conn->handle, conn);
	spq_deliver_notices(conn);
	return rc;
}

int
SPQflush(SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return -1;
	return spqgo_flush(conn->handle);
}

int
SPQsetnonblocking(SPGconn *conn, int arg)
{
	if (!spq_conn_usable(conn))
		return -1;
	if (spqgo_conn_int(conn->handle, SPQ_INT_STATUS) == SPQ_CONNECTION_BAD)
		return -1;
	return spqgo_set_nonblocking(conn->handle, arg);
}

int
SPQisnonblocking(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return 0;
	if (spqgo_conn_int(conn->handle, SPQ_INT_STATUS) == SPQ_CONNECTION_BAD)
		return 0;
	return spqgo_is_nonblocking(conn->handle);
}
