/* sjni_conn.c - connect, finish and the session accessors. */
#include <errno.h>
#include <limits.h>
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
		struct pollfd p;
		int			wait_ms = -1;
		int			rc;

		if (timeout_ms > 0)
		{
			struct timespec now;
			uintmax_t	seconds;
			long		nanos;
			long		millis;
			jlong		left;

			if (clock_gettime(CLOCK_MONOTONIC, &now) != 0)
				return poll_failed;
			/* Ordered samples: unsigned subtraction avoids signed overflow. */
			seconds = (uintmax_t) now.tv_sec - (uintmax_t) start.tv_sec;
			nanos = now.tv_nsec - start.tv_nsec;
			if (nanos < 0)
			{
				seconds--;
				nanos += 1000000000L;
			}
			if (seconds > (uintmax_t) (timeout_ms / 1000))
				return "timeout expired";
			left = timeout_ms - (jlong) seconds * 1000;
			millis = nanos / 1000000;
			if (left <= millis)
				return "timeout expired";
			left -= millis;
			wait_ms = left > INT_MAX ? INT_MAX : (int) left;
		}
		p.fd = sjni_pq.socket(conn->pg);
		if (p.fd < 0)
			return poll_failed;
		p.events = state == SJNI_POLLING_READING ? POLLIN : POLLOUT;
		p.revents = 0;
		rc = poll(&p, 1, wait_ms);
		if (rc == 0 || (rc < 0 && errno == EINTR))
			continue;
		if (rc < 0 || (p.revents & POLLNVAL) ||
			!(p.revents & (p.events | POLLERR | POLLHUP)))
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
