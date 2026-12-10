/* sjni_notify.c - notifications with a timed wait. */
#include <poll.h>
#include <string.h>
#include <time.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnNotify.h"

/* Return 1 for eligible readiness, 0 for expiry, -1 with a waiting diagnostic. */
static int
wait_notification(sjni_conn *conn, jlong timeout_ms, const struct timespec *start,
				  const char **failure)
{
	short		revents = 0;
	int			saved_errno = 0;
	int			rc;

	rc = sjni_wait_poll(conn->pg, sjni_pq.socket, 1, POLLIN,
						timeout_ms, start, &revents, &saved_errno);
	if (rc == SJNI_POLL_TIMEOUT)
		return 0;
	if (rc == SJNI_POLL_CLOCK_ERROR)
	{
		*failure = "monotonic clock failed";
		return -1;
	}
	if (rc == SJNI_POLL_BAD_FD)
	{
		*failure = "invalid socket descriptor";
		return -1;
	}
	if (rc == SJNI_POLL_ERROR)
	{
		*failure = strerror(saved_errno);
		return -1;
	}
	if (revents & POLLNVAL)
	{
		*failure = "poll reported POLLNVAL";
		return -1;
	}
	if (revents == 0 || (revents & ~(POLLIN | POLLERR | POLLHUP)))
	{
		*failure = "unexpected poll events";
		return -1;
	}
	return 1;
}

JNIEXPORT jobjectArray JNICALL
Java_org_stuntgres_pq_ConnNotify_notifies0(JNIEnv *env, jclass cls, jlong handle,
										   jlong timeout_ms)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgnotify *first = NULL;
	sjni_pgnotify *last = NULL;
	sjni_pgnotify *n;
	jobjectArray out = NULL;
	jclass		ncls;
	jmethodID	ctor;
	int			count = 0;
	struct timespec start;
	int			started = 0;
	const char *wait_failure = NULL;

	(void) cls;
	if (conn == NULL)
		return NULL;
	for (;;)
	{
		if (!sjni_pq.consumeInput(conn->pg))
		{
			sjni_throw_conn(env, conn, "reading notifications");
			goto done;
		}
		while ((n = sjni_pq.notifies(conn->pg)) != NULL)
		{
			n->next = NULL;
			if (last != NULL)
				last->next = n;
			else
				first = n;
			last = n;
			count++;
		}
		if (count > 0 || timeout_ms == 0)
			break;
		if (timeout_ms > 0 && !started)
		{
			if (clock_gettime(CLOCK_MONOTONIC, &start) != 0)
			{
				wait_failure = "monotonic clock failed";
				break;
			}
			started = 1;
		}
		if (wait_notification(conn, timeout_ms, &start, &wait_failure) <= 0)
			break;
	}
	if (wait_failure != NULL)
	{
		sjni_throw(env, SJNI_KIND_CALL_FAILED, "waiting for notifications failed: %s",
				   wait_failure);
		goto done;
	}
	if ((ncls = (*env)->FindClass(env, "org/stuntgres/pq/PqNotification")) == NULL)
		goto done;
	if ((ctor = (*env)->GetMethodID(env, ncls, "<init>", "(I[B[B)V")) == NULL)
		goto done;
	if ((out = (*env)->NewObjectArray(env, count, ncls, NULL)) == NULL)
		goto done;
	n = first;
	for (int i = 0; i < count; i++, n = n->next)
	{
		jbyteArray	channel = sjni_new_bytes(env, n->relname, strlen(n->relname));
		jbyteArray	payload = NULL;
		jobject		item = NULL;

		if (channel == NULL)
			goto fail;
		if ((payload = sjni_new_bytes(env, n->extra, strlen(n->extra))) == NULL)
			goto item_fail;
		item = (*env)->NewObject(env, ncls, ctor, (jint) n->be_pid, channel, payload);
		if ((*env)->ExceptionCheck(env) || item == NULL)
			goto item_fail;
		(*env)->SetObjectArrayElement(env, out, i, item);
		if ((*env)->ExceptionCheck(env))
			goto item_fail;
		(*env)->DeleteLocalRef(env, channel);
		(*env)->DeleteLocalRef(env, payload);
		(*env)->DeleteLocalRef(env, item);
		continue;

item_fail:
		(*env)->DeleteLocalRef(env, channel);
		if (payload != NULL)
			(*env)->DeleteLocalRef(env, payload);
		if (item != NULL)
			(*env)->DeleteLocalRef(env, item);
		goto fail;
	}
	goto done;

fail:
	out = NULL;
done:
	while (first != NULL)
	{
		n = first->next;
		sjni_pq.freemem(first);
		first = n;
	}
	return out;
}
