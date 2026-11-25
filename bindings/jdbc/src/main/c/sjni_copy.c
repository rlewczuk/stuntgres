/* sjni_copy.c - the three COPY calls. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnCopy.h"

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnCopy_putCopyData0(JNIEnv *env, jclass cls, jlong handle,
											jbyteArray jbuffer, jint offset, jint length)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *buffer;
	int			rc;

	(void) cls;
	if (conn == NULL)
		return -2;
	if ((buffer = sjni_alloc(env, (size_t) length)) == NULL)
		return -2;
	(*env)->GetByteArrayRegion(env, jbuffer, offset, length, (jbyte *) buffer);
	if ((*env)->ExceptionCheck(env))
	{
		free(buffer);
		return -2;
	}
	rc = sjni_pq.putCopyData(conn->pg, buffer, length);
	free(buffer);
	return rc;
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnCopy_putCopyEnd0(JNIEnv *env, jclass cls, jlong handle,
										   jbyteArray jerror)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *error = NULL;
	int			rc;

	(void) cls;
	if (conn == NULL)
		return -2;
	if (jerror != NULL && (error = sjni_dup_bytes(env, jerror, NULL)) == NULL)
		return -2;
	rc = sjni_pq.putCopyEnd(conn->pg, error);
	free(error);
	return rc;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnCopy_getCopyData0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *buffer = NULL;
	jbyteArray	row;
	int			n;

	if (conn == NULL)
		return (jobject) cls;
	n = sjni_pq.getCopyData(conn->pg, &buffer, 0);
	if (n == -1)
		return NULL;
	if (n < 0 || buffer == NULL)
	{
		sjni_throw_conn(env, conn, "reading COPY data");
		return (jobject) cls;
	}
	row = sjni_new_bytes(env, buffer, (size_t) n);
	sjni_pq.freemem(buffer);
	return row == NULL ? (jobject) cls : (jobject) row;
}
