#pragma once

#include <poll.h>
#include <string>

#include "doctest.h"
#include "libspq-fe.h"
#include "libspq-ext.h"

// The drop function arrives with LIBSPQ-CABI-14-CONTROL. A weak reference lets
// this header use it as soon as the library has it and not before.
extern "C" int SPQXclusterDrop(const char *host, const char *port, char *errbuf,
                               int errbufsize) __attribute__((weak));

namespace spqtest {

// A cluster of its own for one test case. Declare it before the connections that
// use it, so they are finished first and the drop at scope end succeeds.
struct Cluster {
    std::string host;
    explicit Cluster(const char *name) : host(std::string("t-") + name) {}
    ~Cluster() {
        char errbuf[256];
        if (SPQXclusterDrop) SPQXclusterDrop(host.c_str(), "5432", errbuf, sizeof errbuf);
    }
    std::string conninfo(const char *rest = "dbname=app user=alice") const {
        return "host=" + host + " " + rest;
    }
};

struct Conn {
    SPGconn *c;
    explicit Conn(const Cluster &cluster, const char *rest = "dbname=app user=alice")
        : c(SPQconnectdb(cluster.conninfo(rest).c_str())) {}
    ~Conn() { if (c) SPQfinish(c); }
    Conn(const Conn &) = delete;
    Conn &operator=(const Conn &) = delete;
    operator SPGconn *() const { return c; }
};

struct Result {
    SPGresult *r;
    explicit Result(SPGresult *res) : r(res) {}
    ~Result() { SPQclear(r); }
    Result(const Result &) = delete;
    Result &operator=(const Result &) = delete;
    operator SPGresult *() const { return r; }
};

// Waits until the readiness descriptor is readable; false after timeout_ms.
inline bool wait_readable(SPGconn *c, int timeout_ms = 10000) {
    pollfd p{SPQsocket(c), POLLIN, 0};
    return poll(&p, 1, timeout_ms) == 1;
}
inline bool is_readable(SPGconn *c) { return wait_readable(c, 0); }

}  // namespace spqtest
