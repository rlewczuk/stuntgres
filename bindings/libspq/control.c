#include "spq_int.h"
#include "_cgo_export.h"

#include <stdlib.h>
#include <string.h>

static void
copy_message(const char *message, size_t length, char *errbuf, int errbufsize)
{
	size_t copied;

	if (errbuf == NULL || errbufsize <= 0)
		return;
	copied = (size_t) errbufsize - 1;
	if (copied > length)
		copied = length;
	memcpy(errbuf, message, copied);
	errbuf[copied] = '\0';
}

int
SPQXclusterDrop(const char *host, const char *port, char *errbuf, int errbufsize)
{
	char *message;

	if (spq_in_child())
	{
		copy_message(spq_child_message, strlen(spq_child_message) - 1,
					 errbuf, errbufsize);
		return 0;
	}
	message = spqgo_cluster_drop((char *) host, (char *) port);
	if (message == NULL)
		return 1;
	copy_message(message, strlen(message), errbuf, errbufsize);
	free(message);
	return 0;
}

int
SPQXreset(SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_reset_database(conn->handle);
}
