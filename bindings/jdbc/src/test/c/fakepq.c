/*
 * fakepq.c - stand-in target library for the tests of the loader and of the load
 * native method. It defines the symbols of the shim's function table under the
 * prefix FAKE_PREFIX and nothing behind them: every function returns 0 unless
 * another file of src/test/c defines it (the definitions here are weak).
 *
 *   FAKE_PREFIX     symbol prefix, for example SPQ
 *   FAKE_OPTIONAL   define to add the optional functions
 *   FAKE_BROKEN     define to leave out two required functions (notifies, getCopyData)
 */
#include "sjni.h"

#define PASTE2(a, b) a##b
#define PASTE(a, b) PASTE2(a, b)
#define FAKE(name) PASTE(FAKE_PREFIX, name)
#define EXPORT __attribute__((visibility("default")))

#ifdef FAKE_BROKEN
#define notifies fake_left_out_1
#define getCopyData fake_left_out_2
#endif

/* Weak, so that another file of src/test/c can give a function a body of its own. */
#define X(name, ret, args) \
	EXPORT __attribute__((weak)) void *FAKE(name)(void); \
	void *FAKE(name)(void) { return (void *) 0; }
SJNI_REQUIRED_FUNCTIONS(X)
#ifdef FAKE_OPTIONAL
SJNI_OPTIONAL_FUNCTIONS(X)
#endif
#undef X
