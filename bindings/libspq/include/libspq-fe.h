/*
 * libspq-fe.h
 *	  Public interface of libspq, the C binding of the embedded stuntgres engine.
 *	  See docs/LIBSPQ.md. This is the skeleton; LIBSPQ-HEADER-01-PUBLIC replaces it
 *	  with the complete header.
 */
#ifndef LIBSPQ_FE_H
#define LIBSPQ_FE_H

#ifdef __cplusplus
extern "C"
{
#endif

#if defined(__GNUC__)
#define SPQ_API __attribute__((visibility("default")))
#else
#define SPQ_API
#endif

SPQ_API extern int SPQlibVersion(void);
SPQ_API extern int SPQisthreadsafe(void);

#ifdef __cplusplus
}
#endif

#endif							/* LIBSPQ_FE_H */
