#include "spq_int.h"
#include "_cgo_export.h"

#include <string.h>

char *
SPQresultErrorField(const SPGresult *res, int fieldcode)
{
	if (res == NULL)
		return NULL;
	for (int i = res->nerrFields; i > 0; i--)
	{
		if (res->errFields[i - 1].code == fieldcode)
			return res->errFields[i - 1].value;
	}
	return NULL;
}

char *
SPQresultVerboseErrorMessage(const SPGresult *res, SPGVerbosity verbosity,
							 SPGContextVisibility show_context)
{
	if (res == NULL || (res->status != SPGRES_FATAL_ERROR &&
						res->status != SPGRES_NONFATAL_ERROR))
		return strdup("PGresult is not an error result\n");
	if (res->nerrFields == 0)
		return strdup(res->errMsg != NULL && res->errMsg[0] != '\0' ?
					  res->errMsg : "no error message available\n");
	if (spq_in_child())
		return NULL;
	return spqgo_format_error((SPGresult *) res, verbosity, show_context);
}

SPGVerbosity
SPQsetErrorVerbosity(SPGconn *conn, SPGVerbosity verbosity)
{
	if (!spq_conn_usable(conn))
		return SPQERRORS_DEFAULT;
	return (SPGVerbosity) spqgo_set_error_verbosity(conn->handle, verbosity);
}

SPGContextVisibility
SPQsetErrorContextVisibility(SPGconn *conn, SPGContextVisibility show_context)
{
	if (!spq_conn_usable(conn))
		return SPQSHOW_CONTEXT_ERRORS;
	return (SPGContextVisibility) spqgo_set_error_context_visibility(conn->handle,
																 show_context);
}

SPQnoticeReceiver
SPQsetNoticeReceiver(SPGconn *conn, SPQnoticeReceiver proc, void *arg)
{
	SPQnoticeReceiver old;

	if (conn == NULL)
		return NULL;
	old = conn->hooks.noticeRec;
	if (proc != NULL)
	{
		conn->hooks.noticeRec = proc;
		conn->hooks.noticeRecArg = arg;
	}
	return old;
}

SPQnoticeProcessor
SPQsetNoticeProcessor(SPGconn *conn, SPQnoticeProcessor proc, void *arg)
{
	SPQnoticeProcessor old;

	if (conn == NULL)
		return NULL;
	old = conn->hooks.noticeProc;
	if (proc != NULL)
	{
		conn->hooks.noticeProc = proc;
		conn->hooks.noticeProcArg = arg;
	}
	return old;
}
