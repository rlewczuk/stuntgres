/*
 * fake_cluster.c - stand-in bodies of the two extensions that need no connection,
 * for the unit tests of org.stuntgres.pq.PqCluster. Only the complete stand-in
 * (FAKE_OPTIONAL) has them.
 */
#include <stdio.h>
#include <string.h>

#include "sjni.h"

#define PASTE2(a, b) a##b
#define PASTE(a, b) PASTE2(a, b)
#define FAKE(name) PASTE(FAKE_PREFIX, name)
#define EXPORT __attribute__((visibility("default")))

#ifdef FAKE_OPTIONAL
EXPORT const char *FAKE(Xversion)(void);
EXPORT int FAKE(XclusterDrop)(const char *host, const char *port, char *errbuf, int errbufsize);

const char *
FAKE(Xversion)(void)
{
	return "0.0.0-fake";
}

/* Succeeds for every cluster except "busy", which has open connections. */
int
FAKE(XclusterDrop)(const char *host, const char *port, char *errbuf, int errbufsize)
{
	if (strcmp(host, "busy") != 0)
		return 1;
	snprintf(errbuf, (size_t) errbufsize, "cluster \"%s\" (port %s) has open connections",
			 host, port);
	return 0;
}
#endif
