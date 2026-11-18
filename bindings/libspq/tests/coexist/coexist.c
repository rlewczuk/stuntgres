#include <stdio.h>

#include "libspq-fe.h"

int			PQlibVersion(void);
int			fatalf(void);

int
main(void)
{
	if (SPQlibVersion() != 180006 || PQlibVersion() != 42 || fatalf() != 7)
	{
		fprintf(stderr, "coexist: libspq and the libpq stand-in interfere\n");
		return 1;
	}
	return 0;
}
