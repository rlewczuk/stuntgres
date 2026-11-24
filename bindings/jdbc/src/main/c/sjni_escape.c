/* sjni_escape.c - literal and identifier escaping, client encoding. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_ConnEscape.h"

static jbyteArray
escape(JNIEnv *env, jlong handle, jbyteArray jtext, int identifier)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	jbyteArray	out;
	char	   *text;
	char	   *escaped;
	jsize		len;

	if (conn == NULL)
		return NULL;
	if ((text = sjni_dup_bytes(env, jtext, &len)) == NULL)
		return NULL;
	escaped = identifier
		? sjni_pq.escapeIdentifier(conn->pg, text, (size_t) len)
		: sjni_pq.escapeLiteral(conn->pg, text, (size_t) len);
	free(text);
	if (escaped == NULL)
	{
		sjni_throw_conn(env, conn, identifier ? "escaping an identifier" : "escaping a literal");
		return NULL;
	}
	out = sjni_new_bytes(env, escaped, strlen(escaped));
	sjni_pq.freemem(escaped);
	return out;
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnEscape_escapeLiteral0(JNIEnv *env, jclass cls, jlong handle,
												jbyteArray jtext)
{
	(void) cls;
	return escape(env, handle, jtext, 0);
}

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_ConnEscape_escapeIdentifier0(JNIEnv *env, jclass cls, jlong handle,
												   jbyteArray jtext)
{
	(void) cls;
	return escape(env, handle, jtext, 1);
}

JNIEXPORT jint JNICALL
Java_org_stuntgres_pq_ConnEscape_setClientEncoding0(JNIEnv *env, jclass cls, jlong handle,
													jbyteArray jname)
{
	sjni_conn  *conn = sjni_conn_of(env, handle);
	char	   *name;
	int			rc;

	(void) cls;
	if (conn == NULL)
		return -2;
	if ((name = sjni_dup_bytes(env, jname, NULL)) == NULL)
		return -2;
	rc = sjni_pq.setClientEncoding(conn->pg, name);
	free(name);
	return rc;
}
