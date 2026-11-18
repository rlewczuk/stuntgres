#include "libspq-fe.h"
#include "libspq-ext.h"

int
SPQlibVersion(void)
{
	return 180006;
}

int
SPQisthreadsafe(void)
{
	return 1;
}

const char *
SPQXversion(void)
{
	return "0.1.0";
}
