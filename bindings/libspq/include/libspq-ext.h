/*
 * libspq-ext.h
 *	  Functions of libspq that libpq does not have. See docs/LIBSPQ.md section 6.
 */
#ifndef LIBSPQ_EXT_H
#define LIBSPQ_EXT_H

#include "libspq-fe.h"

#ifdef __cplusplus
extern "C"
{
#endif

SPQ_API extern const char *SPQXversion(void);
SPQ_API extern int SPQXclusterDrop(const char *host, const char *port, char *errbuf, int errbufsize);
SPQ_API extern int SPQXreset(SPGconn *conn);
SPQ_API extern int SPQXdump(SPGconn *conn, char **buffer, size_t *length);
SPQ_API extern int SPQXrestore(SPGconn *conn, const char *buffer, size_t length);
SPQ_API extern int SPQXsetNoticeQueue(SPGconn *conn, int enable);
SPQ_API extern SPGresult *SPQXnextNotice(SPGconn *conn);

SPQ_API extern int SPQXsendBindPortal(SPGconn *conn, const char *portalName, const char *stmtName,
									  int nParams, const char *const *paramValues,
									  const int *paramLengths, const int *paramFormats, int resultFormat);
SPQ_API extern int SPQXsendExecutePortal(SPGconn *conn, const char *portalName, int maxRows);
SPQ_API extern SPGresult *SPQXbindPortal(SPGconn *conn, const char *portalName, const char *stmtName,
										 int nParams, const char *const *paramValues,
										 const int *paramLengths, const int *paramFormats, int resultFormat);
SPQ_API extern SPGresult *SPQXexecutePortal(SPGconn *conn, const char *portalName, int maxRows);
SPQ_API extern int SPQXresultSuspended(const SPGresult *res);

#ifdef __cplusplus
}
#endif

#endif							/* LIBSPQ_EXT_H */
