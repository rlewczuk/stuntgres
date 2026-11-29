/* sjni_portal.c - bind a portal, execute it in slices, close it. */
#include <stdlib.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnPrepared.h"

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_bindPortal0(JNIEnv *env, jclass cls, jlong handle,
											   jbyteArray jportal, jbyteArray jstatement,
											   jintArray jtypes, jobjectArray jvalues,
											   jintArray jformats)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_params params;
	sjni_pgresult *res;
	char	   *portal = NULL;
	char	   *statement = NULL;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if (sjni_pq.XbindPortal == NULL)
	{
		sjni_throw(env, SJNI_KIND_CALL_FAILED, "the loaded library has no bindPortal");
		return NULL;
	}
	if ((portal = sjni_dup_bytes(env, jportal, NULL)) == NULL)
		return NULL;
	if ((statement = sjni_dup_bytes(env, jstatement, NULL)) == NULL)
	{
		free(portal);
		return NULL;
	}
	if (!sjni_params_load(env, jtypes, jvalues, jformats, &params))
	{
		sjni_params_free(&params);
		free(statement);
		free(portal);
		return NULL;
	}
	res = sjni_pq.XbindPortal(conn->pg, portal, statement, params.count, params.values,
							  params.lengths, params.formats, 0);
	sjni_params_free(&params);
	free(statement);
	free(portal);
	return sjni_result_to_java(env, conn, res);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_executePortal0(JNIEnv *env, jclass cls, jlong handle,
												  jbyteArray jportal, jint maxRows)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	char	   *portal;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if (sjni_pq.XexecutePortal == NULL)
	{
		sjni_throw(env, SJNI_KIND_CALL_FAILED, "the loaded library has no executePortal");
		return NULL;
	}
	if ((portal = sjni_dup_bytes(env, jportal, NULL)) == NULL)
		return NULL;
	res = sjni_pq.XexecutePortal(conn->pg, portal, maxRows);
	free(portal);
	return sjni_result_to_java(env, conn, res);
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_ConnPrepared_closePortal0(JNIEnv *env, jclass cls, jlong handle,
												jbyteArray jportal)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	sjni_pgresult *res;
	char	   *portal;

	(void) cls;
	if (conn == NULL)
		return NULL;
	if (sjni_pq.closePortal == NULL)
	{
		sjni_throw(env, SJNI_KIND_CALL_FAILED, "the loaded library has no closePortal");
		return NULL;
	}
	if ((portal = sjni_dup_bytes(env, jportal, NULL)) == NULL)
		return NULL;
	res = sjni_pq.closePortal(conn->pg, portal);
	free(portal);
	return sjni_result_to_java(env, conn, res);
}