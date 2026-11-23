/* sjni_cluster.c - the SPQX extensions without a connection: version, cluster drop. */
#include <stdlib.h>
#include <string.h>

#include "sjni.h"
#include "org_stuntgres_pq_PqCluster.h"

JNIEXPORT jbyteArray JNICALL
Java_org_stuntgres_pq_PqCluster_version0(JNIEnv *env, jclass cls)
{
	const char *version;

	(void) cls;
	if (!sjni_require_loaded(env))
		return NULL;
	version = sjni_pq.Xversion();
	return sjni_new_bytes(env, version, strlen(version));
}

JNIEXPORT jobject JNICALL
Java_org_stuntgres_pq_PqCluster_clusterDrop0(JNIEnv *env, jclass cls, jbyteArray jhost,
										 jbyteArray jport)
{
	char		errbuf[1024];
	char	   *host;
	char	   *port;
	int			ok;
	jbyteArray out;

	if (!sjni_require_loaded(env))
		return (jobject) cls;
	if ((host = sjni_dup_bytes(env, jhost, NULL)) == NULL)
		return (jobject) cls;
	if ((port = sjni_dup_bytes(env, jport, NULL)) == NULL)
	{
		free(host);
		return (jobject) cls;
	}
	errbuf[0] = '\0';
	ok = sjni_pq.XclusterDrop(host, port, errbuf, (int) sizeof errbuf);
	free(host);
	free(port);
	if (ok)
		return NULL;
	out = sjni_new_bytes(env, errbuf, strlen(errbuf));
	return out == NULL ? (jobject) cls : (jobject) out;
}
