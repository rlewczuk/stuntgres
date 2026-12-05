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

/*
 * Delivers the notices of the Go call that just returned; then, when that call
 * would block, waits until the connection is readable. Returns 1 when the call
 * should be made again, 0 when its value is final (also when the wait fails: a
 * call that would block returned its failure value).
 */
int
spq_wait_again(SPGconn *conn, int would_block)
{
	spq_deliver_notices(conn);
	return would_block && spq_wait_readable(conn);
}

SPGresult *
SPQgetResult(SPGconn *conn)
{
	int			would_block = 0;
	SPGresult  *res;

	if (!spq_conn_usable(conn))
		return NULL;
	do
		res = spqgo_get_result(conn->handle, conn, &would_block);
	while (spq_wait_again(conn, would_block));
	return res;
}
