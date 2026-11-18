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

#ifdef __cplusplus
}
#endif

#endif							/* LIBSPQ_EXT_H */
