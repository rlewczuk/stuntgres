/* sjni_conn.c - connect, finish and the session accessors. */
#include <poll.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnBase.h"

/* NULL means library terminal; otherwise return the native failure diagnostic. */
static const char *
finish_connect(sjni_conn *conn, jlong timeout_ms)
{
	const char *poll_failed = "connection poll failed";
	struct timespec start;
	int			state = SJNI_POLLING_WRITING;

	if (timeout_ms > 0 && clock_gettime(CLOCK_MONOTONIC, &start) != 0)
		return poll_failed;

	for (;;)
	{
		short		events = state == SJNI_POLLING_READING ? POLLIN : POLLOUT;
		short		revents = 0;
		int			rc;

		rc = sjni_wait_poll(conn->pg, sjni_pq.socket, 0, events,
							timeout_ms, &start, &revents, NULL);
		if (rc == SJNI_POLL_TIMEOUT)
			return "timeout expired";
		if (rc != SJNI_POLL_READY || (revents & POLLNVAL) ||
			!(revents & (events | POLLERR | POLLHUP)))
			return poll_failed;
		state = sjni_pq.connectPoll(conn->pg);
		if (state == SJNI_POLLING_OK || state == SJNI_POLLING_FAILED)
			return NULL;
		if (state != SJNI_POLLING_READING && state != SJNI_POLLING_WRITING)
			return poll_failed;
	}
}

JNIEXPORT jlong JNICALL
Java_org_stuntgres_pq_ConnBase_connect0(JNIEnv *env, jclass cls, jbyteArray jconninfo,
										jlong timeout_ms)
{
	char	   *conninfo;
	sjni_conn  *conn;
	const char *failure = NULL;

	(void) cls;
	if (!sjni_require_loaded(env))
		return 0;
	if ((conninfo = sjni_dup_bytes(env, jconninfo, NULL)) == NULL)
		return 0;
	conn = sjni_alloc(env, sizeof *conn);
	if (conn == NULL)
	{
		free(conninfo);
		return 0;
	}
	memset(conn, 0, sizeof *conn);
	conn->pg = sjni_pq.connectStart(conninfo);
	free(conninfo);
	if (conn->pg == NULL)
	{
		free(conn);
		sjni_throw(env, SJNI_KIND_OUT_OF_MEMORY,
				   "out of memory: the library returned no connection object");
		return 0;
	}
	sjni_notice_install(conn);
	if (sjni_pq.status(conn->pg) != SJNI_CONNECTION_BAD)
		failure = finish_connect(conn, timeout_ms);
	if (failure != NULL)
	{
		sjni_pq.finish(conn->pg);
		sjni_notice_discard(conn);
		free(conn);
		sjni_throw(env, SJNI_KIND_CONNECT_FAILED, "%s", failure);
		return 0;
	}
	return (jlong) (intptr_t) conn;
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_ConnBase_finish0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = (sjni_conn *) (intptr_t) handle;

	(void) env;
	(void) cls;
	if (conn == NULL)
		return;
	sjni_pq.finish(conn->pg);
	sjni_notice_discard(conn);
	free(conn);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnBase_status0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);

	(void) cls;
	return conn == NULL ? -1 : sjni_pq.status(conn->pg);
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnBase_errorMessage0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	const char *message;

	(void) cls;
	if (conn == NULL)
		return NULL;
	message = sjni_pq.errorMessage(conn->pg);
	if (message == NULL)
		message = "";
	return sjni_new_bytes(env, message, strlen(message));
}
