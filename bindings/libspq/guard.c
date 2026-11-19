#include <pthread.h>
#include <signal.h>

#include "spq_int.h"

const char	spq_child_message[] =
"libspq cannot be used in a process forked after the library was loaded\n";

static volatile sig_atomic_t spq_forked;

static void
spq_atfork_child(void)
{
	spq_forked = 1;
}

__attribute__((constructor))
static void
spq_guard_init(void)
{
	pthread_atfork(NULL, NULL, spq_atfork_child);
}

int
spq_in_child(void)
{
	return spq_forked != 0;
}
