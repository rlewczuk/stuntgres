/* sjni_load_broker.h - private cooperative-admission interface, never installed. */
#ifndef SJNI_LOAD_BROKER_H
#define SJNI_LOAD_BROKER_H

#include <pthread.h>
#include <stdatomic.h>
#include <stddef.h>
#include <stdint.h>
#include <sys/stat.h>

struct broker {
    uint64_t magic;
    uint32_t abi, size;
    _Atomic(void *) provider;
    uint32_t resident, reserved;
    uint64_t dev, ino;
    void *target;
    char *path, *prefix;
    uintptr_t bias, witness;
    pthread_mutex_t mutex;
    pthread_cond_t condition;
    uint32_t inflight;
};
#define OFFSET(field, value) \
    _Static_assert(offsetof(struct broker, field) == (value), #field " offset")
_Static_assert(sizeof(void *) == 8 && sizeof(uintptr_t) == 8, "LP64 pointers");
_Static_assert(sizeof(long) == 8 && ATOMIC_POINTER_LOCK_FREE == 2, "LP64 atomic ABI");
_Static_assert(sizeof(_Atomic(void *)) == 8, "provider atomic size");
_Static_assert(_Alignof(_Atomic(void *)) == 8, "provider atomic alignment");
_Static_assert(_Alignof(struct broker) == 8, "broker alignment");
OFFSET(magic, 0);
OFFSET(abi, 8);
OFFSET(size, 12);
OFFSET(provider, 16);
OFFSET(resident, 24);
OFFSET(reserved, 28);
OFFSET(dev, 32);
OFFSET(ino, 40);
OFFSET(target, 48);
OFFSET(path, 56);
OFFSET(prefix, 64);
OFFSET(bias, 72);
OFFSET(witness, 80);
OFFSET(mutex, 88);
#if defined(__x86_64__)
_Static_assert(sizeof(pthread_mutex_t) == 40, "x86-64 mutex ABI");
OFFSET(condition, 128);
OFFSET(inflight, 176);
_Static_assert(sizeof(struct broker) == 184, "x86-64 full broker ABI");
#elif defined(__aarch64__)
_Static_assert(sizeof(pthread_mutex_t) == 48, "AArch64 mutex ABI");
OFFSET(condition, 136);
OFFSET(inflight, 184);
_Static_assert(sizeof(struct broker) == 192, "AArch64 full broker ABI");
#else
#error Unsupported broker architecture
#endif
_Static_assert(sizeof(pthread_cond_t) == 48, "condition ABI");
_Static_assert(_Alignof(pthread_mutex_t) == 8, "mutex alignment");
_Static_assert(_Alignof(pthread_cond_t) == 8, "condition alignment");
#undef OFFSET

/* STOP means unknown ownership: propagate without cleanup, reporting or retry. */
enum sjni_broker_result { SJNI_BROKER_STOP = -1, SJNI_BROKER_FAILED, SJNI_BROKER_OK };
__attribute__((visibility("hidden"))) struct broker *
sjni_broker_discover(const char *path, char *err, size_t errsize);
__attribute__((visibility("hidden"))) int
sjni_broker_reserve(struct broker *b, const char *path, char *err, size_t errsize);
__attribute__((visibility("hidden"))) int
sjni_broker_release(struct broker *b);
__attribute__((visibility("hidden"))) int
sjni_broker_complete(struct broker *b, int *failure);
__attribute__((visibility("hidden"))) int
sjni_broker_legacy_guard(const char *path, const struct stat *st, char *err, size_t errsize);
__attribute__((visibility("hidden"))) int
sjni_broker_target_witness(void *handle, uintptr_t *bias, uintptr_t *witness);
__attribute__((visibility("hidden"))) int
sjni_broker_mapping_gone(uintptr_t bias, uintptr_t witness);
__attribute__((visibility("hidden"))) const char *
sjni_broker_loader_error(void);

#endif
