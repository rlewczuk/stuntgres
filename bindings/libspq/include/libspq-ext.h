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

#ifdef __cplusplus
}
#endif

#endif							/* LIBSPQ_EXT_H */
