#include <errno.h>
#include <poll.h>
#include "spq_int.h"
#include "_cgo_export.h"

int
SPQsendQuery(SPGconn *conn, const char *query)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_send_query(conn->handle, (char *) query);
}

int
spq_wait_readable(SPGconn *conn)
{
	struct pollfd pfd;

	pfd.fd = SPQsocket(conn);
	if (pfd.fd < 0)
		return 0;
	pfd.events = POLLIN;
	for (;;)
	{
		int			rc;

		pfd.revents = 0;
		rc = poll(&pfd, 1, -1);
		if (rc > 0)
			return 1;
		if (rc < 0 && errno != EINTR)
			return 0;
	}
}

SPGresult *
SPQgetResult(SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return NULL;
	for (;;)
	{
		int			would_block = 0;
		SPGresult  *res = spqgo_get_result(conn->handle, conn, &would_block);

		spq_deliver_notices(conn);
		if (!would_block)
			return res;
		if (!spq_wait_readable(conn))
			return NULL;
	}
}
