/* sjni_cancel.c - the cancel handle. */
#include "sjni.h"
#include "org_stuntgres_pq_PqCancel.h"

JNIEXPORT jlong JNICALL
Java_org_stuntgres_pq_PqCancel_getCancel0(JNIEnv *env, jclass cls, jlong handle)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgcancel *cancel;

	(void) cls;
	if (conn == NULL)
		return 0;
	cancel = sjni_pq.getCancel(conn->pg);
	if (cancel == NULL)
		sjni_throw_conn(env, conn, "creating the cancel handle");
	return (jlong) (intptr_t) cancel;
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqCancel_cancel0(JNIEnv *env, jclass cls, jlong cancel)
{
	char		errbuf[256];
	size_t		n = 0;
	jbyteArray out;

	if ((*env)->ExceptionCheck(env))
		return (jobject) cls;
	errbuf[0] = '\0';
	if (sjni_pq.cancel((sjni_pgcancel *) (intptr_t) cancel, errbuf, (int) sizeof errbuf))
		return NULL;
	while (errbuf[n] != '\0')
		n++;
	out = sjni_new_bytes(env, errbuf, n);
	return out == NULL ? (jobject) cls : (jobject) out;
}

JNIEXPORT void JNICALL
Java_org_stuntgres_pq_PqCancel_freeCancel0(JNIEnv *env, jclass cls, jlong cancel)
{
	(void) env;
	(void) cls;
	if (cancel != 0)
		sjni_pq.freeCancel((sjni_pgcancel *) (intptr_t) cancel);
}
