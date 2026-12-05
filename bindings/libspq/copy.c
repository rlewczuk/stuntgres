#include "spq_int.h"
#include "_cgo_export.h"

int
SPQputCopyData(SPGconn *conn, const char *buffer, int nbytes)
{
	int			rc;

	if (!spq_conn_usable(conn))
		return -1;
	rc = spqgo_put_copy_data(conn->handle, conn, (char *) buffer, nbytes);
	spq_deliver_notices(conn);
	return rc;
}

int
SPQputCopyEnd(SPGconn *conn, const char *errormsg)
{
	if (!spq_conn_usable(conn))
		return -1;
	return spqgo_put_copy_end(conn->handle, (char *) errormsg);
}

int
SPQgetCopyData(SPGconn *conn, char **buffer, int async)
{
	int			rc;

	if (buffer == NULL)
		return -2;
	*buffer = NULL;
	if (!spq_conn_usable(conn))
		return -2;
	do
		rc = spqgo_get_copy_data(conn->handle, conn, buffer);
	while (spq_wait_again(conn, rc == 0 && !async));
	return rc == 0 && !async ? -2 : rc;
}
