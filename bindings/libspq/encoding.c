#include "spq_int.h"
#include "_cgo_export.h"

#include <stdlib.h>

int
SPQclientEncoding(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return -1;
	return spqgo_client_encoding(conn->handle);
}

int
SPQsetClientEncoding(SPGconn *conn, const char *encoding)
{
	char       *stmt;
	SPGresult  *res;
	int         rc;

	if (!spq_conn_usable(conn) || encoding == NULL)
		return -1;
	stmt = spqgo_client_encoding_statement((char *) encoding);
	if (stmt == NULL)
		return -1;
	res = SPQexec(conn, stmt);
	free(stmt);
	rc = (res != NULL && SPQresultStatus(res) == SPGRES_COMMAND_OK) ? 0 : -1;
	SPQclear(res);
	return rc;
}

const char *
spg_encoding_to_char(int encoding)
{
	static char *names[64];
	char       *name;
	char       *expected = NULL;

	if (encoding < 0 || encoding >= 64)
		return "";
	name = __atomic_load_n(&names[encoding], __ATOMIC_ACQUIRE);
	if (name != NULL)
		return name;
	if (spq_in_child())
		return "";
	name = spqgo_encoding_to_char(encoding);
	if (name == NULL)
		return "";
	if (!__atomic_compare_exchange_n(&names[encoding], &expected, name, 0,
									__ATOMIC_ACQ_REL, __ATOMIC_ACQUIRE))
	{
		free(name);
		name = expected;
	}
	return name;
}

int
spg_char_to_encoding(const char *name)
{
	if (name == NULL || spq_in_child())
		return -1;
	return spqgo_char_to_encoding((char *) name);
}
