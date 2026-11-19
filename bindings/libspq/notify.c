#include <poll.h>
#include <stdlib.h>
#include <string.h>
#include <sys/time.h>
#include "spq_int.h"
#include "_cgo_export.h"

SPGnotify *
spq_notify_new(const char *relname, int be_pid, const char *extra)
{
	size_t channel_size = strlen(relname) + 1;
	size_t payload_size = strlen(extra) + 1;
	SPGnotify *n = malloc(sizeof(*n) + channel_size + payload_size);

	if (n == NULL)
		return NULL;
	n->relname = (char *) (n + 1);
	n->extra = n->relname + channel_size;
	memcpy(n->relname, relname, channel_size);
	memcpy(n->extra, extra, payload_size);
	n->be_pid = be_pid;
	n->next = NULL;
	return n;
}

SPGnotify *
SPQnotifies(SPGconn *conn)
{
	SPGnotify *n;

	if (!spq_conn_usable(conn))
		return NULL;
	n = spqgo_notifies(conn->handle, conn);
	spq_deliver_notices(conn);
	return n;
}

spg_usec_time_t
SPQgetCurrentTimeUSec(void)
{
	struct timeval tv;

	gettimeofday(&tv, NULL);
	return (spg_usec_time_t) tv.tv_sec * 1000000 + tv.tv_usec;
}

int
SPQsocketPoll(int sock, int forRead, int forWrite, spg_usec_time_t end_time)
{
	struct pollfd pfd;
	int timeout;

	if (!forRead && !forWrite)
		return 0;
	pfd.fd = sock;
	pfd.events = POLLERR | (forRead ? POLLIN : 0) | (forWrite ? POLLOUT : 0);
	pfd.revents = 0;
	if (end_time == -1)
		timeout = -1;
	else if (end_time == 0)
		timeout = 0;
	else
	{
		spg_usec_time_t now = SPQgetCurrentTimeUSec();

		timeout = end_time <= now ? 0 : (end_time - now) / 1000;
	}
	return poll(&pfd, 1, timeout);
}
