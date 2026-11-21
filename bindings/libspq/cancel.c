#include <errno.h>
#include <fcntl.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

#include "spq_int.h"
#include "_cgo_export.h"

SPGcancel *
SPQgetCancel(SPGconn *conn)
{
	SPGcancel  *cancel;
	int			fd;

	if (!spq_conn_usable(conn))
		return NULL;
	fd = spqgo_conn_int(conn->handle, SPQ_INT_CANCEL_FD);
	if (fd < 0)
		return NULL;
	cancel = malloc(sizeof(*cancel));
	if (cancel == NULL)
		return NULL;
	cancel->fd = fcntl(fd, F_DUPFD_CLOEXEC, 0);
	if (cancel->fd < 0)
	{
		free(cancel);
		return NULL;
	}
	return cancel;
}

int
SPQcancel(SPGcancel *cancel, char *errbuf, int errbufsize)
{
	static const char no_object[] = "PQcancel() -- no cancel object supplied";
	int			saved_errno = errno;
	unsigned char token[8];

	if (cancel == NULL)
	{
		if (errbuf != NULL && errbufsize > 0)
		{
			size_t		n = sizeof(no_object) - 1;

			if (n > (size_t) errbufsize - 1)
				n = (size_t) errbufsize - 1;
			memcpy(errbuf, no_object, n);
			errbuf[n] = '\0';
		}
		return 0;
	}
	/* Echo one immutable command identity without consuming its mailbox record. */
	if (!spq_in_child() &&
		recv(cancel->fd, token, sizeof(token), MSG_PEEK | MSG_DONTWAIT) == (ssize_t) sizeof(token))
		(void) send(cancel->fd, token, sizeof(token), MSG_NOSIGNAL | MSG_DONTWAIT);
	errno = saved_errno;
	return 1;
}

void
SPQfreeCancel(SPGcancel *cancel)
{
	if (cancel != NULL)
	{
		close(cancel->fd);
		free(cancel);
	}
}
