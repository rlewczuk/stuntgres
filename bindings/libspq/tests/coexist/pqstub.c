/* A stand-in for libpq: the same symbol names as the real library, plus one name
 * the cgo runtime also uses internally. */
int
PQlibVersion(void)
{
	return 42;
}

void *
PQexec(void *conn, const char *query)
{
	(void) conn;
	(void) query;
	return 0;
}

int
fatalf(void)
{
	return 7;
}
