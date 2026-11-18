#include "libspq-fe.h"
#include "libspq-ext.h"

int
spq_syntax_build(void)
{
	return SPQlibVersion() + SPQisthreadsafe() + (SPQXversion() != 0);
}
