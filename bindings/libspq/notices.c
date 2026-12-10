#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "spq_int.h"

static void
spq_default_receiver(void *arg, const SPGresult *res)
{
	(void) arg;
	if (res->hooks.noticeProc != NULL)
		res->hooks.noticeProc(res->hooks.noticeProcArg, SPQresultErrorMessage(res));
}

static void
spq_default_processor(void *arg, const char *message)
{
	(void) arg;
	fprintf(stderr, "%s", message);
}

void
spq_default_hooks(struct spq_hooks *hooks)
{
	hooks->noticeRec = spq_default_receiver;
	hooks->noticeRecArg = NULL;
	hooks->noticeProc = spq_default_processor;
	hooks->noticeProcArg = NULL;
}

void
spq_conn_queue_notice(SPGconn *conn, SPGresult *res)
{
	res->next = NULL;
	if (conn->notices_tail != NULL)
		conn->notices_tail->next = res;
	else
		conn->notices_head = res;
	conn->notices_tail = res;
}

SPGresult *
spq_pop_notice(SPGconn *conn)
{
	SPGresult  *res;

	if (conn == NULL || conn->notices_head == NULL)
		return NULL;
	res = conn->notices_head;
	conn->notices_head = res->next;
	if (conn->notices_head == NULL)
		conn->notices_tail = NULL;
	res->next = NULL;
	return res;
}

void
spq_deliver_notices(SPGconn *conn)
{
	SPGresult  *res;

	if (conn->notice_queue)
		return;
	while ((res = spq_pop_notice(conn)) != NULL)
	{
		if (res->hooks.noticeRec != NULL)
			res->hooks.noticeRec(res->hooks.noticeRecArg, res);
		SPQclear(res);
	}
}

void
spq_discard_notices(SPGconn *conn)
{
	SPGresult  *res;

	while ((res = spq_pop_notice(conn)) != NULL)
		SPQclear(res);
}

void
spq_internal_notice(const struct spq_hooks *hooks, const char *fmt, ...)
{
	char text[1024];
	va_list args;
	SPGresult *res;
	char *message;
	size_t len;

	if (hooks->noticeRec == NULL)
		return;
	va_start(args, fmt);
	int rc = vsnprintf(text, sizeof(text), fmt, args);
	va_end(args);
	if (rc < 0)
		return;
	res = spq_result_new(hooks, SPGRES_NONFATAL_ERROR, 0);
	if (res == NULL)
		return;
	len = strlen(text);
	message = malloc(len + 2);
	if (message == NULL)
	{
		SPQclear(res);
		return;
	}
	memcpy(message, text, len);
	message[len] = '\n';
	message[len + 1] = '\0';
	if (!spq_result_set_error(res, message, NULL) ||
		!spq_result_set_error_fields(res, 3) ||
		!spq_result_set_error_field(res, 0, 'M', strdup(text)) ||
		!spq_result_set_error_field(res, 1, 'S', strdup("NOTICE")) ||
		!spq_result_set_error_field(res, 2, 'V', strdup("NOTICE")))
	{
		SPQclear(res);
		return;
	}
	hooks->noticeRec(hooks->noticeRecArg, res);
	SPQclear(res);
}
