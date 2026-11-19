#include "spq_int.h"
#include "_cgo_export.h"

#include <limits.h>

int
SPQXdump(SPGconn *conn, char **buffer, size_t *length)
{
	if (buffer != NULL)
		*buffer = NULL;
	if (length != NULL)
		*length = 0;
	if (buffer == NULL || !spq_conn_usable(conn))
		return 0;
	return spqgo_dump(conn->handle, buffer, length);
}

int
SPQXrestore(SPGconn *conn, const char *buffer, size_t length)
{
	if (!spq_conn_usable(conn) || length > INT_MAX)
		return 0;
	return spqgo_restore(conn->handle, (char *) buffer, length);
}
