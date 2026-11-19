#include "spq_int.h"
#include "_cgo_export.h"

#include <stdlib.h>
#include <string.h>

SPGconn *
spq_conn_alloc(void)
{
	SPGconn    *conn = calloc(1, sizeof(*conn));

	if (conn != NULL)
		spq_default_hooks(&conn->hooks);
	return conn;
}

int
spq_conn_usable(const SPGconn *conn)
{
	return conn != NULL && conn->handle != 0 && !spq_in_child();
}

SPGconn *
SPQconnectdb(const char *conninfo)
{
	SPGconn    *conn = spq_conn_alloc();

	if (conn == NULL)
		return NULL;
	if (spq_in_child())
		return conn;			/* handle 0: SPQ_CONNECTION_BAD, section 7.1 */
	spqgo_connect(conn, (char *) (conninfo != NULL ? conninfo : ""));
	spq_deliver_notices(conn);
	return conn;
}

void
SPQfinish(SPGconn *conn)
{
	struct spq_param *param;

	if (conn == NULL)
		return;
	if (spq_conn_usable(conn))
		spqgo_finish(conn->handle);
	spq_discard_notices(conn);
	for (int i = 0; i < SPQ_STR_COUNT; i++)
		free(conn->str[i]);
	while ((param = conn->params) != NULL)
	{
		conn->params = param->next;
		free(param->name);
		free(param->value);
		free(param);
	}
	free(conn);
}

SPQConnStatusType
SPQstatus(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return SPQ_CONNECTION_BAD;
	return (SPQConnStatusType) spqgo_conn_int(conn->handle, SPQ_INT_STATUS);
}

SPGTransactionStatusType
SPQtransactionStatus(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return SPQTRANS_UNKNOWN;
	return (SPGTransactionStatusType) spqgo_conn_int(conn->handle, SPQ_INT_TRANSACTION_STATUS);
}

static char *
spq_conn_string(const SPGconn *cconn, enum spq_str which)
{
	SPGconn    *conn = (SPGconn *) cconn;
	char	   *value;

	if (!spq_conn_usable(conn))
		return NULL;
	value = spqgo_conn_string(conn->handle, which);
	free(conn->str[which]);
	conn->str[which] = value;
	return value;
}

char *
SPQerrorMessage(const SPGconn *conn)
{
	char	   *value;

	if (conn == NULL)
		return "connection pointer is NULL\n";
	if (!spq_conn_usable(conn))
		return (char *) spq_child_message;
	value = spq_conn_string(conn, SPQ_STR_ERROR);
	return value != NULL ? value : "out of memory\n";
}

char *
SPQdb(const SPGconn *conn)
{
	return spq_conn_string(conn, SPQ_STR_DB);
}

char *
SPQuser(const SPGconn *conn)
{
	return spq_conn_string(conn, SPQ_STR_USER);
}

char *
SPQpass(const SPGconn *conn)
{
	return spq_conn_string(conn, SPQ_STR_PASS);
}

char *
SPQhost(const SPGconn *conn)
{
	return spq_conn_string(conn, SPQ_STR_HOST);
}

char *
SPQport(const SPGconn *conn)
{
	return spq_conn_string(conn, SPQ_STR_PORT);
}

char *
SPQoptions(const SPGconn *conn)
{
	return spq_conn_string(conn, SPQ_STR_OPTIONS);
}

const char *
SPQparameterStatus(const SPGconn *cconn, const char *paramName)
{
	SPGconn    *conn = (SPGconn *) cconn;
	struct spq_param *param;
	char	   *value;

	if (!spq_conn_usable(conn) || paramName == NULL)
		return NULL;
	value = spqgo_parameter_status(conn->handle, (char *) paramName);
	if (value == NULL)
		return NULL;
	for (param = conn->params; param != NULL; param = param->next)
	{
		if (strcmp(param->name, paramName) == 0)
		{
			free(param->value);
			param->value = value;
			return value;
		}
	}
	param = malloc(sizeof(*param));
	if (param == NULL)
	{
		free(value);
		return NULL;
	}
	param->name = strdup(paramName);
	if (param->name == NULL)
	{
		free(param);
		free(value);
		return NULL;
	}
	param->value = value;
	param->next = conn->params;
	conn->params = param;
	return value;
}

int
SPQprotocolVersion(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_conn_int(conn->handle, SPQ_INT_PROTOCOL_VERSION);
}

int
SPQserverVersion(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_conn_int(conn->handle, SPQ_INT_SERVER_VERSION);
}

int
SPQbackendPID(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return 0;
	return spqgo_conn_int(conn->handle, SPQ_INT_BACKEND_PID);
}

int
SPQsocket(const SPGconn *conn)
{
	if (!spq_conn_usable(conn))
		return -1;
	return spqgo_conn_int(conn->handle, SPQ_INT_SOCKET);
}
