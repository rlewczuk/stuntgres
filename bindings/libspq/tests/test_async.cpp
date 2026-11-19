#include <cerrno>
#include <chrono>
#include <cstdio>
#include <string>
#include <sys/wait.h>
#include <unistd.h>
#include "spqtest.h"

namespace {
void complete(SPGconn *c) {
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
    while (SPQisBusy(c)) {
        REQUIRE(std::chrono::steady_clock::now() < deadline);
        REQUIRE(spqtest::wait_readable(c, 1000));
        REQUIRE(SPQconsumeInput(c) == 1);
    }
}
void defaults(SPGconn *c) {
    CHECK(SPQconsumeInput(c) == 0);
    CHECK(SPQisBusy(c) == 0);
    CHECK(SPQflush(c) == -1);
    CHECK(SPQsetnonblocking(c, 1) == -1);
    CHECK(SPQisnonblocking(c) == 0);
}
struct Capture {
    FILE *file = std::tmpfile();
    int saved = -1;
    Capture() {
        REQUIRE(file != nullptr);
        std::fflush(stderr);
        saved = dup(STDERR_FILENO);
        REQUIRE(saved >= 0);
        REQUIRE(dup2(fileno(file), STDERR_FILENO) >= 0);
    }
    std::string text() {
        std::fflush(stderr);
        REQUIRE(std::fseek(file, 0, SEEK_SET) == 0);
        std::string s;
        char b[256];
        size_t n;
        while ((n = std::fread(b, 1, sizeof b, file))) s.append(b, n);
        return s;
    }
    ~Capture() {
        std::fflush(stderr);
        if (saved >= 0) { dup2(saved, STDERR_FILENO); close(saved); }
        if (file) std::fclose(file);
    }
};
}

TEST_CASE("async: descriptor") {
    spqtest::Cluster cluster("async-descriptor");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsocket(conn) >= 0);
    CHECK_FALSE(spqtest::is_readable(conn));
    pollfd p{SPQsocket(conn), POLLOUT, 0};
    REQUIRE(poll(&p, 1, 0) == 1);
    CHECK((p.revents & POLLOUT) != 0);
    REQUIRE(SPQsendQuery(conn, "SELECT 42") == 1);
    REQUIRE(spqtest::wait_readable(conn));
    REQUIRE(SPQconsumeInput(conn) == 1);
    complete(conn);
    spqtest::Result r(SPQgetResult(conn));
    REQUIRE(r.r != nullptr);
    CHECK(SPQresultStatus(r) == SPGRES_TUPLES_OK);
    REQUIRE(SPQgetResult(conn) == nullptr);
    CHECK_FALSE(spqtest::is_readable(conn));
}

TEST_CASE("async: consume and busy") {
    spqtest::Cluster cluster("async-busy");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT pg_sleep(0.2)") == 1);
    REQUIRE(SPQisBusy(conn) == 1);
    complete(conn);
    spqtest::Result r(SPQgetResult(conn));
    REQUIRE(r.r != nullptr);
    CHECK(SPQresultStatus(r) == SPGRES_TUPLES_OK);
    CHECK(SPQntuples(r) == 1);
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("async: flags") {
    spqtest::Cluster cluster("async-flags");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(SPQisnonblocking(conn) == 0);
    CHECK(SPQflush(conn) == 0);
    CHECK(SPQsetnonblocking(conn, 1) == 0);
    CHECK(SPQisnonblocking(conn) == 1);
    CHECK(SPQsetnonblocking(conn, -7) == 0);
    CHECK(SPQisnonblocking(conn) == 1);
    CHECK(SPQsetnonblocking(conn, 0) == 0);
    CHECK(SPQisnonblocking(conn) == 0);
    spqtest::Conn bad(cluster, "port=invalid");
    REQUIRE(bad.c != nullptr);
    REQUIRE(SPQstatus(bad) == SPQ_CONNECTION_BAD);
    CHECK(SPQsetnonblocking(bad, 1) == -1);
    CHECK(SPQisnonblocking(bad) == 0);
}

TEST_CASE("async: null connection") {
    spqtest::Cluster cluster("async-null");
    defaults(nullptr);
}

TEST_CASE("async: inherited connection") {
    spqtest::Cluster cluster("async-fork");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsetnonblocking(conn, 1) == 0);
    const pid_t pid = fork();
    REQUIRE(pid >= 0);
    if (pid == 0) {
        alarm(10);
        if (SPQconsumeInput(conn) != 0 || SPQisBusy(conn) != 0) _exit(31);
        if (SPQflush(conn) != -1 || SPQsetnonblocking(conn, 0) != -1) _exit(32);
        if (SPQisnonblocking(conn) != 0) _exit(33);
        _exit(0);
    }
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQisnonblocking(conn) == 1);
}

TEST_CASE("async: notice handoff") {
    spqtest::Cluster cluster("async-notice");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Capture capture;
    REQUIRE(SPQsendQuery(conn, "DO $$ BEGIN RAISE NOTICE 'cabi_async_notice'; END $$") == 1);
    complete(conn);
    CHECK(capture.text() == "NOTICE:  cabi_async_notice\n");
    REQUIRE(SPQconsumeInput(conn) == 1);
    CHECK(SPQisBusy(conn) == 0);
    spqtest::Result r(SPQgetResult(conn));
    REQUIRE(r.r != nullptr);
    CHECK(SPQresultStatus(r) == SPGRES_COMMAND_OK);
    CHECK(SPQgetResult(conn) == nullptr);
    CHECK(capture.text() == "NOTICE:  cabi_async_notice\n");
}

TEST_CASE("async: bad connection hides remembered flag") {
    spqtest::Cluster cluster("async-bad-flag");
    spqtest::Conn victim(cluster);
    spqtest::Conn controller(cluster);
    REQUIRE(SPQstatus(victim) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(controller) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsetnonblocking(victim, 1) == 0);
    REQUIRE(SPQisnonblocking(victim) == 1);
    const int pid = SPQbackendPID(victim);
    REQUIRE(pid > 0);
    const std::string sql = "SELECT pg_terminate_backend(" + std::to_string(pid) + ")";
    REQUIRE(SPQsendQuery(controller, sql.c_str()) == 1);
    spqtest::Result terminated(SPQgetResult(controller));
    REQUIRE(terminated.r != nullptr);
    REQUIRE(SPQresultStatus(terminated) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(terminated) == 1);
    REQUIRE(SPQgetvalue(terminated, 0, 0) != nullptr);
    REQUIRE(std::string(SPQgetvalue(terminated, 0, 0)) == "t");
    REQUIRE(SPQgetResult(controller) == nullptr);
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
    while (SPQstatus(victim) != SPQ_CONNECTION_BAD) {
        REQUIRE(std::chrono::steady_clock::now() < deadline);
        REQUIRE(spqtest::wait_readable(victim, 1000));
        SPQconsumeInput(victim);
        SPQisBusy(victim);
    }
    CHECK(SPQisnonblocking(victim) == 0);
    CHECK(SPQsetnonblocking(victim, 1) == -1);
    CHECK(SPQisnonblocking(victim) == 0);
}
