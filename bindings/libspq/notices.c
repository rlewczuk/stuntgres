#include <string.h>
#include "spq_int.h"

void
spq_default_hooks(struct spq_hooks *hooks)
{
	memset(hooks, 0, sizeof(*hooks));
}

void
spq_deliver_notices(SPGconn *conn)
{
	(void) conn;
}

void
spq_discard_notices(SPGconn *conn)
{
	(void) conn;
}
