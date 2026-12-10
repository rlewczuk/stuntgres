#include "spq_int.h"
#include "_cgo_export.h"

#include <limits.h>
#include <string.h>

char *
SPQescapeLiteral(SPGconn *conn, const char *str, size_t len)
{
	size_t n;

	if (!spq_conn_usable(conn) || str == NULL)
		return NULL;
	n = strnlen(str, len);
	if (n > INT_MAX)
		return NULL;
	return spqgo_escape_literal(conn->handle, (char *) str, n, 0);
}

char *
SPQescapeIdentifier(SPGconn *conn, const char *str, size_t len)
{
	size_t n;

	if (!spq_conn_usable(conn) || str == NULL)
		return NULL;
	n = strnlen(str, len);
	if (n > INT_MAX)
		return NULL;
	return spqgo_escape_literal(conn->handle, (char *) str, n, 1);
}

size_t
SPQescapeStringConn(SPGconn *conn, char *to, const char *from,
					size_t length, int *error)
{
	size_t n;

	if (!spq_conn_usable(conn) || to == NULL || from == NULL)
		goto fail;
	n = strnlen(from, length);
	if (n > INT_MAX)
		goto fail;
	return spqgo_escape_string_conn(conn->handle, to, (char *) from, n, error);

fail:
	if (to != NULL)
		to[0] = '\0';
	if (error != NULL)
		*error = 1;
	return 0;
}

size_t
SPQescapeString(char *to, const char *from, size_t length)
{
	size_t n;

	if (spq_in_child() || to == NULL || from == NULL)
		goto fail;
	n = strnlen(from, length);
	if (n > INT_MAX)
		goto fail;
	return spqgo_escape_string(to, (char *) from, n);

fail:
	if (to != NULL)
		to[0] = '\0';
	return 0;
}

unsigned char *
SPQescapeByteaConn(SPGconn *conn, const unsigned char *from,
				   size_t from_length, size_t *to_length)
{
	if (!spq_conn_usable(conn) || from_length > INT_MAX)
		return NULL;
	return spqgo_escape_bytea(conn->handle, (unsigned char *) from,
							 from_length, to_length);
}

unsigned char *
SPQescapeBytea(const unsigned char *from, size_t from_length, size_t *to_length)
{
	if (spq_in_child() || from_length > INT_MAX)
		return NULL;
	return spqgo_escape_bytea(0, (unsigned char *) from, from_length, to_length);
}

unsigned char *
SPQunescapeBytea(const unsigned char *strtext, size_t *retbuflen)
{
	size_t n;

	if (spq_in_child() || strtext == NULL)
		return NULL;
	n = strlen((const char *) strtext);
	if (n > INT_MAX)
		return NULL;
	return spqgo_unescape_bytea((unsigned char *) strtext, n, retbuflen);
}
