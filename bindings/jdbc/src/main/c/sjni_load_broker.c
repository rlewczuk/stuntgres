/* sjni_load_broker.c - ordinary-C discovery, election and logical-flight control. */
#include <dlfcn.h>
#include <elf.h>
#include <link.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "sjni_load_broker.h"

#define BROKER_MAGIC UINT64_C(0x534A4E494C4F4144)
#define BROKER_GETTER "stuntgres_jni_load_broker_v1"
static struct broker own_broker = {
    .magic = BROKER_MAGIC, .abi = 1, .size = sizeof(struct broker),
    .provider = ATOMIC_VAR_INIT(NULL),
    .mutex = PTHREAD_MUTEX_INITIALIZER, .condition = PTHREAD_COND_INITIALIZER
};
static _Atomic(struct broker *) broker_cache;

__attribute__((visibility("default"))) void *
stuntgres_jni_load_broker_v1(void)
{
    return &own_broker;
}

/* All record/name/segment storage is in one malloc-aligned owned arena. */
struct segment {
    uintptr_t lo, hi;
    uint32_t flags;
};
struct object {
    struct object *next;
    char *name;
    struct segment *segments;
    size_t nsegments;
    uintptr_t bias, witness;
    void *pin;
    struct link_map *map;
    struct broker *descriptor;
};
struct snapshot {
    void *arena;
    size_t capacity, used;
    struct object *first, *last;
    unsigned long long adds, subs;
    int mode, seen;
    const char *failure;
};

static int
snapshot_callback(struct dl_phdr_info *info, size_t supplied, void *data)
{
    struct snapshot *s = data;
    size_t count = 0, bytes, namesize, alignment = _Alignof(max_align_t);
    struct object *o = NULL;
    if (supplied < offsetof(struct dl_phdr_info, dlpi_subs) + sizeof info->dlpi_subs) {
        s->failure = "loaded-object metadata lacks removal generation";
        return 1;
    }
    if (!s->seen) {
        s->adds = info->dlpi_adds;
        s->subs = info->dlpi_subs;
        s->seen = 1;
    } else if (s->subs != info->dlpi_subs) {
        s->failure = "removal generation changed inside snapshot";
        return 1;
    }
    if (s->mode == 2)
        return 1;
    if (info->dlpi_name == NULL || (info->dlpi_phnum && info->dlpi_phdr == NULL)) {
        s->failure = "invalid loaded-object metadata";
        return 1;
    }
    for (size_t i = 0; i < info->dlpi_phnum; i++) {
        const ElfW(Phdr) *p = &info->dlpi_phdr[i];
        if (p->p_type != PT_LOAD)
            continue;
        if (p->p_vaddr > UINTPTR_MAX - info->dlpi_addr ||
            p->p_memsz > UINTPTR_MAX - (info->dlpi_addr + p->p_vaddr)) {
            s->failure = "loaded-object segment extent overflow";
            return 1;
        }
        count++;
    }
    namesize = strlen(info->dlpi_name);
    if (namesize == SIZE_MAX || count > (SIZE_MAX - sizeof(struct object)) /
                                              sizeof(struct segment)) {
        s->failure = "loaded-object snapshot size overflow";
        return 1;
    }
    bytes = sizeof(struct object) + count * sizeof(struct segment);
    if (++namesize > SIZE_MAX - bytes ||
        bytes + namesize > SIZE_MAX - (alignment - 1)) {
        s->failure = "loaded-object snapshot size overflow";
        return 1;
    }
    bytes = (bytes + namesize + alignment - 1) & ~(alignment - 1);
    if (bytes > SIZE_MAX - s->used ||
        (s->mode == 1 && bytes > s->capacity - s->used)) {
        s->failure = "loaded-object snapshot capacity exhausted";
        return 1;
    }
    if (s->mode == 1) {
        o = (struct object *) ((char *) s->arena + s->used);
        o->segments = (struct segment *) (o + 1);
        o->name = (char *) (o->segments + count);
        memcpy(o->name, info->dlpi_name, namesize);
        o->bias = info->dlpi_addr;
        for (size_t i = 0; i < info->dlpi_phnum; i++) {
            const ElfW(Phdr) *p = &info->dlpi_phdr[i];
            if (p->p_type == PT_LOAD) {
                struct segment *segment = &o->segments[o->nsegments++];
                segment->lo = info->dlpi_addr + p->p_vaddr;
                segment->hi = segment->lo + p->p_memsz;
                segment->flags = p->p_flags;
                if (o->nsegments == 1)
                    o->witness = segment->lo;
            }
        }
        if (s->last != NULL)
            s->last->next = o;
        else
            s->first = o;
        s->last = o;
    }
    s->used += bytes;
    return 0;
}

static int
snapshot_take(struct snapshot *s)
{
    unsigned long long subs;
    memset(s, 0, sizeof *s);
    dl_iterate_phdr(snapshot_callback, s);
    if (s->failure != NULL || !s->seen)
        return 0;
    subs = s->subs;
    s->capacity = s->used;
    s->arena = calloc(1, s->capacity ? s->capacity : 1);
    if (s->arena == NULL) {
        s->failure = "out of memory for loaded-object snapshot";
        return 0;
    }
    s->mode = 1;
    s->used = 0;
    s->seen = 0;
    dl_iterate_phdr(snapshot_callback, s);
    if (!s->seen || s->subs != subs)
        s->failure = "loaded objects were removed during snapshot";
    return s->failure == NULL;
}

static int
generation_matches(unsigned long long subs)
{
    struct snapshot generation = {.mode = 2};
    dl_iterate_phdr(snapshot_callback, &generation);
    return generation.seen && generation.failure == NULL && generation.subs == subs;
}

static int
contains(const struct object *o, uintptr_t address, size_t bytes, uint32_t flags)
{
    if (bytes > UINTPTR_MAX - address)
        return 0;
    for (size_t i = 0; i < o->nsegments; i++) {
        const struct segment *segment = &o->segments[i];
        if ((segment->flags & flags) == flags && address >= segment->lo &&
            address + bytes <= segment->hi)
            return 1;
    }
    return 0;
}

const char *
sjni_broker_loader_error(void)
{
    const char *text = dlerror();
    return text != NULL ? text : "native loader supplied no error detail";
}

/* Pin all named maps first; copied bounds are not trusted until generation validation. */
static int
pin_object(struct object *o, char *reason, size_t reason_size)
{
    o->pin = dlopen(o->name, RTLD_NOLOAD | RTLD_LAZY | RTLD_LOCAL);
    if (o->pin == NULL) {
        snprintf(reason, reason_size, "cannot pin %s: %s", o->name, sjni_broker_loader_error());
        return 0;
    }
    if (dlinfo(o->pin, RTLD_DI_LINKMAP, &o->map) != 0) {
        snprintf(reason, reason_size, "cannot identify %s: %s", o->name, sjni_broker_loader_error());
        return 0;
    }
    if (o->map == NULL || (uintptr_t) o->map->l_addr != o->bias ||
        o->map->l_name == NULL || strcmp(o->map->l_name, o->name) != 0 ||
        o->nsegments == 0) {
        snprintf(reason, reason_size, "pinned mapping differs from snapshot for %s", o->name);
        return 0;
    }
    return 1;
}

/* Every named map is now pinned and its copied bounds removal-validated. */
static int
probe_object(struct object *o)
{
    Dl_info address;
    struct link_map *defining = NULL;
    const ElfW(Sym) *symbol = NULL;
    struct broker *descriptor;
    void *entry;
    void *(*getter)(void);
    dlerror();
    entry = dlsym(o->pin, BROKER_GETTER);
    if (entry == NULL)
        return dlerror() != NULL ? 1 : 0;
    if (!dladdr1(entry, &address, (void **) &defining, RTLD_DL_LINKMAP))
        return 0;
    if (defining != o->map)
        return 1; /* Dependency-inherited getter: not this object's participant. */
    if (!contains(o, (uintptr_t) entry, 1, PF_R | PF_X) ||
        !dladdr1(entry, &address, (void **) &symbol, RTLD_DL_SYMENT) ||
        symbol == NULL || !contains(o, (uintptr_t) symbol, sizeof *symbol, PF_R))
        return -1;
    if (ELF64_ST_BIND(symbol->st_info) != STB_GLOBAL ||
        ELF64_ST_TYPE(symbol->st_info) != STT_FUNC ||
        ELF64_ST_VISIBILITY(symbol->st_other) != STV_DEFAULT ||
        symbol->st_shndx == SHN_UNDEF || address.dli_sname == NULL ||
        strcmp(address.dli_sname, BROKER_GETTER) != 0 || symbol->st_size == 0 ||
        symbol->st_value > UINTPTR_MAX - o->bias ||
        o->bias + symbol->st_value != (uintptr_t) entry ||
        !contains(o, (uintptr_t) entry, symbol->st_size, PF_R | PF_X))
        return -1;
    *(void **) &getter = entry;
    descriptor = getter();
    if (descriptor == NULL || (uintptr_t) descriptor % _Alignof(struct broker) ||
        !dladdr1(descriptor, &address, (void **) &defining, RTLD_DL_LINKMAP) ||
        defining != o->map ||
        !contains(o, (uintptr_t) descriptor, offsetof(struct broker, dev), PF_R))
        return -1;
    if (descriptor->magic != BROKER_MAGIC || descriptor->abi != 1 ||
        descriptor->size != sizeof(struct broker) ||
        !contains(o, (uintptr_t) descriptor, sizeof *descriptor, PF_R | PF_W))
        return -1;
    if (descriptor->reserved != 0)
        return -1;
    o->descriptor = descriptor;
    return 1;
}

struct broker *
sjni_broker_discover(const char *path, char *err, size_t errsize)
{
    struct snapshot s;
    struct object *first = NULL, *elected = NULL;
    struct broker *result = NULL;
    const char *reason = NULL;
    char inspection[512] = "cannot identify getter's defining object";
    if (!snapshot_take(&s)) {
        reason = s.failure != NULL ? s.failure : "empty loaded-object inspection";
        goto done;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        if (o->name[0] != '\0' && !pin_object(o, inspection, sizeof inspection)) {
            reason = inspection;
            goto done;
        }
    }
    /* No symbol/header/storage access may precede this ABA/removal barrier. */
    if (!generation_matches(s.subs)) {
        reason = "loaded objects removed before completed pinning";
        goto done;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        int status;
        void *marker;
        if (o->name[0] == '\0')
            continue;
        status = probe_object(o);
        if (status < 0) {
            snprintf(err, errsize,
                     "cannot load %s: incompatible native loader coordination ABI from %s",
                     path, o->name);
            goto done;
        }
        if (status == 0) {
            reason = inspection;
            goto done;
        }
        if (o->descriptor == NULL)
            continue;
        if (first == NULL)
            first = o;
        marker = atomic_load_explicit(&o->descriptor->provider, memory_order_acquire);
        if (marker != NULL) {
            if (marker != o->pin) {
                reason = "elected provider marker does not identify its pinned object";
                goto done;
            }
            if (elected != NULL) {
                snprintf(err, errsize,
                         "cannot load %s: multiple native loader coordinators are already elected",
                         path);
                goto done;
            }
            elected = o;
        }
    }
    if (first == NULL || !generation_matches(s.subs)) {
        reason = "participant missing or loaded objects removed before completed pinning";
        goto done;
    }
    if (elected == NULL) {
        void *expected = NULL;
        elected = first;
        if (atomic_compare_exchange_strong_explicit(&first->descriptor->provider,
                &expected, first->pin, memory_order_acq_rel, memory_order_acquire)) {
            first->pin = NULL; /* Exactly this NOLOAD reference transfers forever. */
        } else if (expected != first->pin) {
            reason = "elected provider marker changed to an invalid handle";
            goto done;
        }
        /* On loss, keep and close our temporary obligation even for equal handles. */
    }
    result = elected->descriptor;
    {
        struct broker *cached = atomic_load_explicit(&broker_cache, memory_order_acquire);
        if (cached != NULL && cached != result) {
            reason = "elected provider differs from this shim's verified provider";
            result = NULL;
            goto done;
        }
    }
    atomic_store_explicit(&broker_cache, result, memory_order_release);
 done:
    for (struct object *o = s.first; o != NULL; o = o->next)
        if (o->pin != NULL)
            dlclose(o->pin);
    free(s.arena);
    if (reason != NULL)
        snprintf(err, errsize, "cannot load %s: cannot inspect loaded native objects: %s",
                 path, reason);
    return result;
}

int
sjni_broker_legacy_guard(const char *path, const struct stat *selected, char *err, size_t errsize)
{
    struct snapshot s;
    const char *base = strrchr(path, '/') + 1;
    int ok = 0;
    if (!snapshot_take(&s)) {
        snprintf(err, errsize, "cannot load %s: cannot inspect loaded native objects: %s",
                 path, s.failure != NULL ? s.failure : "empty loaded-object inspection");
        goto done;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        const char *slash = strrchr(o->name, '/');
        struct stat st;
        if (o->name[0] == '\0' || strcmp(slash ? slash + 1 : o->name, base) != 0)
            continue;
        if (stat(o->name, &st) == 0 && st.st_dev == selected->st_dev &&
            st.st_ino == selected->st_ino)
            continue;
        snprintf(err, errsize,
                 "cannot load %s: another copy is already loaded in this process from %s",
                 path, o->name);
        goto done;
    }
    if (!generation_matches(s.subs)) {
        snprintf(err, errsize,
                 "cannot load %s: cannot inspect loaded native objects: removal during legacy check",
                 path);
        goto done;
    }
    ok = 1;
 done:
    free(s.arena);
    return ok;
}

/* Called unlocked while a live target reference keeps its map readable. */
int
sjni_broker_target_witness(void *handle, uintptr_t *bias, uintptr_t *witness)
{
    struct link_map *map = NULL;
    struct snapshot s;
    int found = 0;
    if (dlinfo(handle, RTLD_DI_LINKMAP, &map) != 0 || map == NULL || map->l_name == NULL)
        return 0;
    if (!snapshot_take(&s)) {
        free(s.arena);
        return 0;
    }
    for (struct object *o = s.first; o != NULL; o = o->next)
        if (o->bias == (uintptr_t) map->l_addr && strcmp(o->name, map->l_name) == 0 &&
            o->nsegments != 0) {
            *bias = o->bias;
            *witness = o->witness;
            found++;
        }
    found = found == 1 && generation_matches(s.subs);
    free(s.arena);
    return found;
}

/* Unknown/surviving mappings stay resident; no released handle is inspected. */
int
sjni_broker_mapping_gone(uintptr_t bias, uintptr_t witness)
{
    struct snapshot s;
    int gone = 1;
    if (!snapshot_take(&s)) {
        free(s.arena);
        return 0;
    }
    for (struct object *o = s.first; o != NULL; o = o->next) {
        if (o->bias == bias || contains(o, witness, 1, 0))
            gone = 0;
    }
    gone = gone && generation_matches(s.subs);
    free(s.arena);
    return gone;
}

/* A raw nonzero return proves neither held nor released; never infer ownership. */
int
sjni_broker_release(struct broker *b)
{
    return pthread_mutex_unlock(&b->mutex) == 0 ? SJNI_BROKER_OK : SJNI_BROKER_STOP;
}

int
sjni_broker_reserve(struct broker *b, const char *path, char *err, size_t errsize)
{
    int rc = pthread_mutex_lock(&b->mutex);
    if (rc != 0)
        return SJNI_BROKER_STOP;
    while (b->inflight) {
        rc = pthread_cond_wait(&b->condition, &b->mutex);
        if (rc != 0) {
            /* Conforming nonrobust wait errors leave this mutex owned. */
            if (sjni_broker_release(b) == SJNI_BROKER_STOP)
                return SJNI_BROKER_STOP;
            snprintf(err, errsize, "cannot load %s: cannot inspect loaded native objects: %s",
                     path, strerror(rc));
            return SJNI_BROKER_FAILED;
        }
    }
    b->inflight = 1;
    return sjni_broker_release(b);
}

/* Broadcast failure does not revoke established ownership: still release once. */
int
sjni_broker_complete(struct broker *b, int *failure)
{
    int rc = pthread_mutex_lock(&b->mutex);
    if (rc != 0)
        return SJNI_BROKER_STOP;
    b->inflight = 0;
    rc = pthread_cond_broadcast(&b->condition);
    if (rc != 0 && *failure == 0)
        *failure = rc;
    return sjni_broker_release(b);
}
