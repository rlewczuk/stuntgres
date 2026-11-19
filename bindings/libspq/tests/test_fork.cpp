#include <cerrno>
#include <csignal>
#include <cstring>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"

namespace {
volatile sig_atomic_t child_stage = 10;
void child_timeout(int) { _exit(child_stage); }
}

TEST_CASE("fork: child is refused") {
    spqtest::Cluster cluster("fork-child-refused");
    spqtest::Conn parent(cluster);
    REQUIRE(parent.c != nullptr);
    REQUIRE(SPQstatus(parent) == SPQ_CONNECTION_OK);
    const int socket = SPQsocket(parent);
    REQUIRE(socket >= 0);
    const std::string conninfo = cluster.conninfo();
    const char *child_message =
        "libspq cannot be used in a process forked after the library was loaded\n";
    const pid_t pid = fork();
    if (pid == 0) {
        alarm(10);
        if (signal(SIGALRM, child_timeout) == SIG_ERR) _exit(11);
        SPGconn *fresh = SPQconnectdb(conninfo.c_str());
        if (fresh == nullptr) _exit(1);
        if (SPQstatus(fresh) != SPQ_CONNECTION_BAD) _exit(2);
        const char *error = SPQerrorMessage(fresh);
        if (error == nullptr || std::strcmp(error, child_message) != 0) _exit(3);
        if (SPQsocket(fresh) != -1) _exit(4);
        if (SPQstatus(parent) != SPQ_CONNECTION_BAD) _exit(5);
        error = SPQerrorMessage(parent);
        if (error == nullptr || std::strcmp(error, child_message) != 0) _exit(6);
        if (SPQsocket(parent) != -1) _exit(7);
        child_stage = 8;
        SPQfinish(fresh);
        child_stage = 9;
        SPQfinish(parent);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do {
        waited = waitpid(pid, &status, 0);
    } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQstatus(parent) == SPQ_CONNECTION_OK);
    CHECK(std::strcmp(SPQerrorMessage(parent), "") == 0);
    CHECK(SPQsocket(parent) == socket);
    CHECK(SPQsocket(parent) >= 0);
}

TEST_CASE("fork: results in the child") {
    spqtest::Cluster cluster("fork-results-child");
    spqtest::Conn parent(cluster);
    REQUIRE(parent.c != nullptr);
    REQUIRE(SPQstatus(parent) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(parent, "SELECT 'inherited result'") == 1);
    spqtest::Result result(SPQgetResult(parent));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(result) == 1);
    REQUIRE(SPQnfields(result) == 1);
    REQUIRE(SPQgetResult(parent) == nullptr);
    const pid_t pid = fork();
    if (pid == 0) {
        alarm(10);
        child_stage = 20;
        if (signal(SIGALRM, child_timeout) == SIG_ERR) _exit(21);
        const char *value = SPQgetvalue(result, 0, 0);
        if (value == nullptr || std::strcmp(value, "inherited result") != 0) _exit(22);
        if (SPQgetlength(result, 0, 0) != 16) _exit(23);
        child_stage = 24;
        SPQclear(result);
        child_stage = 25;
        if (SPQsendQuery(parent, "SELECT 1") != 0) _exit(26);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do {
        waited = waitpid(pid, &status, 0);
    } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    REQUIRE(WEXITSTATUS(status) == 0);
    CHECK(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    CHECK(SPQgetlength(result, 0, 0) == 16);
    const char *value = SPQgetvalue(result, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, "inherited result") == 0);
    CHECK(SPQstatus(parent) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(parent, "SELECT 2") == 1);
    spqtest::Result resumed(SPQgetResult(parent));
    REQUIRE(resumed.r != nullptr);
    CHECK(SPQresultStatus(resumed) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(resumed) == 1);
    value = SPQgetvalue(resumed, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, "2") == 0);
    CHECK(SPQgetResult(parent) == nullptr);
}

TEST_CASE("fork: exec in the child") {
    spqtest::Cluster cluster("fork-exec-child");
    spqtest::Conn parent(cluster);
    REQUIRE(parent.c != nullptr);
    REQUIRE(SPQstatus(parent) == SPQ_CONNECTION_OK);
    const int socket = SPQsocket(parent);
    REQUIRE(socket >= 0);
    const pid_t pid = fork();
    if (pid == 0) {
        child_stage = 30;
        alarm(10);
        if (signal(SIGALRM, child_timeout) == SIG_ERR) _exit(31);
        if (SPQexec(parent, "SELECT 1") != nullptr) _exit(32);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do {
        waited = waitpid(pid, &status, 0);
    } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    REQUIRE(WEXITSTATUS(status) == 0);
    CHECK(SPQstatus(parent) == SPQ_CONNECTION_OK);
    CHECK(SPQsocket(parent) == socket);
    CHECK(SPQsocket(parent) >= 0);
    spqtest::Result resumed(SPQexec(parent, "SELECT 42"));
    REQUIRE(resumed.r != nullptr);
    REQUIRE(SPQresultStatus(resumed) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(resumed) == 1);
    REQUIRE(SPQnfields(resumed) == 1);
    REQUIRE(SPQgetisnull(resumed, 0, 0) == 0);
    const char *value = SPQgetvalue(resumed, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, "42") == 0);
    spqtest::Result extra(SPQgetResult(parent));
    CHECK(extra.r == nullptr);
    CHECK(SPQsocket(parent) == socket);
    CHECK(SPQsocket(parent) >= 0);
}

#include <chrono>
#include <memory>

TEST_CASE("fork: cancel in the child") {
    spqtest::Cluster cluster("fork-cancel-child");
    spqtest::Conn parent(cluster), observer(cluster);
    REQUIRE(parent.c != nullptr);
    REQUIRE(observer.c != nullptr);
    std::unique_ptr<SPGcancel, decltype(&SPQfreeCancel)> cancel(SPQgetCancel(parent), SPQfreeCancel);
    REQUIRE(cancel != nullptr);
    using Clock = std::chrono::steady_clock;
    const auto deadline = Clock::now() + std::chrono::seconds(8);
    auto next = [&](SPGconn *c) {
        while (SPQisBusy(c)) {
            auto left = std::chrono::duration_cast<std::chrono::milliseconds>(deadline - Clock::now()).count();
            REQUIRE(left > 0);
            pollfd p{SPQsocket(c), POLLIN, 0};
            REQUIRE(p.fd >= 0);
            const int rc = poll(&p, 1, static_cast<int>(left));
            if (rc < 0 && errno == EINTR) continue;
            REQUIRE(rc == 1);
            REQUIRE(SPQconsumeInput(c) == 1);
        }
        REQUIRE(Clock::now() < deadline);
        return SPQgetResult(c);
    };
    const int backend = SPQbackendPID(parent);
    REQUIRE(backend > 0);
    REQUIRE(SPQsendQuery(parent, "SELECT pg_sleep(1)") == 1);
    const std::string query = "select exists (select 1 from pg_stat_activity where pid = " +
        std::to_string(backend) + " and state = 'active' and query = 'SELECT pg_sleep(1)' and wait_event = 'PgSleep')";
    bool admitted = false;
    while (!admitted) {
        REQUIRE(SPQsendQuery(observer, query.c_str()) == 1);
        spqtest::Result r(next(observer));
        REQUIRE(r.r != nullptr);
        REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
        REQUIRE(SPQntuples(r) == 1);
        REQUIRE(SPQnfields(r) == 1);
        REQUIRE(SPQgetisnull(r, 0, 0) == 0);
        const char *value = SPQgetvalue(r, 0, 0);
        REQUIRE(value != nullptr);
        REQUIRE((std::strcmp(value, "t") == 0 || std::strcmp(value, "f") == 0));
        admitted = std::strcmp(value, "t") == 0;
        spqtest::Result extra(next(observer));
        REQUIRE(extra.r == nullptr);
    }
    const pid_t pid = fork();
    if (pid == 0) {
        child_stage = 40;
        if (signal(SIGALRM, child_timeout) == SIG_ERR) _exit(41);
        alarm(5);
        if (SPQgetCancel(parent) != nullptr) _exit(42);
        char error[64];
        if (SPQcancel(cancel.get(), error, sizeof error) != 1) _exit(43);
        child_stage = 44;
        SPQfreeCancel(cancel.get());
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    REQUIRE(WEXITSTATUS(status) == 0);
    // No parent cancellation: the original one-second sleep completes naturally.
    spqtest::Result result(next(parent));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    spqtest::Result terminal(next(parent));
    REQUIRE(terminal.r == nullptr);
    REQUIRE(SPQtransactionStatus(parent) == SPQTRANS_IDLE);
    REQUIRE(SPQsendQuery(parent, "SELECT 1") == 1);
    spqtest::Result resumed(next(parent));
    REQUIRE(resumed.r != nullptr);
    REQUIRE(SPQresultStatus(resumed) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(resumed) == 1);
    REQUIRE(SPQnfields(resumed) == 1);
    REQUIRE(SPQgetisnull(resumed, 0, 0) == 0);
    REQUIRE(SPQgetvalue(resumed, 0, 0) != nullptr);
    CHECK(std::strcmp(SPQgetvalue(resumed, 0, 0), "1") == 0);
    spqtest::Result extra(next(parent));
    CHECK(extra.r == nullptr);
    CHECK(SPQtransactionStatus(parent) == SPQTRANS_IDLE);
}
