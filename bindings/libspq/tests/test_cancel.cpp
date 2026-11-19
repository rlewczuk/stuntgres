#include <algorithm>
#include <atomic>
#include <cerrno>
#include <chrono>
#include <csignal>
#include <cstring>
#include <memory>
#include <thread>
#include <vector>
#include <unistd.h>
#include "spqtest.h"

namespace {
using Clock = std::chrono::steady_clock;
using Cancel = std::unique_ptr<SPGcancel, decltype(&SPQfreeCancel)>;
struct Joined {
    std::thread thread;
    ~Joined() { if (thread.joinable()) thread.join(); }
};
void ready(SPGconn *c, Clock::time_point deadline) {
    while (SPQisBusy(c)) {
        auto left = std::chrono::duration_cast<std::chrono::milliseconds>(deadline - Clock::now()).count();
        REQUIRE(left > 0);
        pollfd p{SPQsocket(c), POLLIN, 0};
        REQUIRE(p.fd >= 0);
        int rc = poll(&p, 1, static_cast<int>(left));
        if (rc < 0 && errno == EINTR) continue;
        REQUIRE(rc == 1);
        REQUIRE(SPQconsumeInput(c) == 1);
    }
    REQUIRE(Clock::now() < deadline);
}
SPGresult *next(SPGconn *c, Clock::time_point deadline) {
    ready(c, deadline);
    return SPQgetResult(c);
}
void drained(SPGconn *c, Clock::time_point deadline) {
    spqtest::Result extra(next(c, deadline));
    REQUIRE(extra.r == nullptr);
    REQUIRE(SPQtransactionStatus(c) == SPQTRANS_IDLE);
}
void one(SPGresult *r) {
    REQUIRE(r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(r) == 1);
    REQUIRE(SPQnfields(r) == 1);
    REQUIRE(SPQgetisnull(r, 0, 0) == 0);
    REQUIRE(SPQgetvalue(r, 0, 0) != nullptr);
    CHECK(std::strcmp(SPQgetvalue(r, 0, 0), "1") == 0);
}
void fatal(SPGresult *r) {
    REQUIRE(r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_FATAL_ERROR);
    const char *code = SPQresultErrorField(r, SPG_DIAG_SQLSTATE);
    const char *message = SPQresultErrorField(r, SPG_DIAG_MESSAGE_PRIMARY);
    REQUIRE(code != nullptr);
    REQUIRE(message != nullptr);
    CHECK(std::strcmp(code, "57014") == 0);
    CHECK(std::strcmp(message, "canceling statement due to user request") == 0);
}
void healthy(SPGconn *c) {
    const auto deadline = Clock::now() + std::chrono::seconds(3);
    REQUIRE(SPQsendQuery(c, "SELECT 1") == 1);
    spqtest::Result r(next(c, deadline));
    one(r);
    drained(c, deadline);
}
Clock::time_point sleeping(SPGconn *victim, SPGconn *observer) {
    const int pid = SPQbackendPID(victim);
    REQUIRE(pid > 0);
    const auto deadline = Clock::now() + std::chrono::seconds(8);
    const auto admission = Clock::now() + std::chrono::seconds(3);
    REQUIRE(SPQsendQuery(victim, "SELECT pg_sleep(30)") == 1);
    const std::string query = "select exists (select 1 from pg_stat_activity where pid = " +
        std::to_string(pid) + " and state = 'active' and query = 'SELECT pg_sleep(30)' and wait_event = 'PgSleep')";
    for (;;) {
        REQUIRE(Clock::now() < admission);
        REQUIRE(SPQsendQuery(observer, query.c_str()) == 1);
        spqtest::Result r(next(observer, admission));
        REQUIRE(r.r != nullptr);
        REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
        REQUIRE(SPQntuples(r) == 1);
        REQUIRE(SPQnfields(r) == 1);
        REQUIRE(SPQgetisnull(r, 0, 0) == 0);
        const char *value = SPQgetvalue(r, 0, 0);
        REQUIRE(value != nullptr);
        REQUIRE((std::strcmp(value, "t") == 0 || std::strcmp(value, "f") == 0));
        const bool admitted = std::strcmp(value, "t") == 0;
        drained(observer, admission);
        if (admitted) return deadline;
    }
}
void canceled(SPGconn *c, Clock::time_point deadline) {
    spqtest::Result r(next(c, deadline));
    fatal(r);
    drained(c, deadline);
    healthy(c);
}
bool send_cancel(SPGcancel *cancel) {
    char buffer[] = "untouched";
    errno = EDOM;
    const int rc = SPQcancel(cancel, buffer, sizeof buffer);
    const int saved = errno;
    return rc == 1 && saved == EDOM && std::strcmp(buffer, "untouched") == 0;
}
SPGcancel *signal_cancel = nullptr;
volatile sig_atomic_t signal_ran = 0, signal_ok = 0, pipe_seen = 0;
void on_alarm(int) {
    char buffer[] = "ok";
    const int saved = errno;
    const int rc = SPQcancel(signal_cancel, buffer, sizeof buffer);
    signal_ok = rc == 1 && errno == saved && buffer[0] == 'o' && buffer[1] == 'k' && buffer[2] == 0;
    signal_ran = 1;
}
void on_pipe(int) { pipe_seen = 1; }
struct Signals {
    int number;
    struct sigaction old_action{};
    stack_t old_stack{};
    std::vector<char> stack;
    SPGcancel *old_cancel = signal_cancel;
    unsigned old_alarm = 0;
    Clock::time_point started = Clock::now();
    bool action_set = false, stack_set = false, alarm_saved = false;
    explicit Signals(int n) : number(n) {}
    void install(void (*handler)(int), bool alternate) {
        if (alternate) {
            old_alarm = alarm(0);
            alarm_saved = true;
            stack.resize(SIGSTKSZ);
            stack_t replacement{};
            replacement.ss_sp = stack.data();
            replacement.ss_size = stack.size();
            REQUIRE(sigaltstack(&replacement, &old_stack) == 0);
            stack_set = true;
        }
        struct sigaction action{};
        action.sa_handler = handler;
        REQUIRE(sigemptyset(&action.sa_mask) == 0);
        action.sa_flags = alternate ? SA_ONSTACK : 0;
        REQUIRE(sigaction(number, &action, &old_action) == 0);
        action_set = true;
    }
    ~Signals() {
        if (alarm_saved) alarm(0);
        if (action_set) sigaction(number, &old_action, nullptr);
        if (stack_set) sigaltstack(&old_stack, nullptr);
        signal_cancel = old_cancel;
        if (alarm_saved && old_alarm) {
            const auto elapsed = std::chrono::duration_cast<std::chrono::seconds>(Clock::now() - started).count();
            alarm(elapsed < old_alarm ? old_alarm - static_cast<unsigned>(elapsed) : 1);
        }
    }
};
}

TEST_CASE("cancel: running statement") {
    spqtest::Cluster cluster("cancel-running");
    spqtest::Conn victim(cluster), observer(cluster);
    REQUIRE(victim.c != nullptr);
    REQUIRE(observer.c != nullptr);
    Cancel cancel(SPQgetCancel(victim), SPQfreeCancel);
    REQUIRE(cancel != nullptr);
    for (int repeat = 0; repeat < 2; ++repeat) {
        const auto deadline = sleeping(victim, observer);
        bool ok = false;
        Joined sender{std::thread([&] { ok = send_cancel(cancel.get()); })};
        canceled(victim, deadline);
        sender.thread.join();
        CHECK(ok);
    }
}

TEST_CASE("cancel: from a signal handler") {
    spqtest::Cluster cluster("cancel-signal");
    spqtest::Conn victim(cluster), observer(cluster);
    Cancel cancel(SPQgetCancel(victim), SPQfreeCancel);
    REQUIRE(cancel != nullptr);
    Signals signals(SIGALRM);
    signals.install(on_alarm, true);
    signal_cancel = cancel.get();
    signal_ran = signal_ok = 0;
    const auto deadline = sleeping(victim, observer);
    alarm(1);
    canceled(victim, deadline);
    CHECK(signal_ran == 1);
    CHECK(signal_ok == 1);
}

TEST_CASE("cancel: idle has no effect") {
    spqtest::Cluster cluster("cancel-idle");
    spqtest::Conn conn(cluster);
    Cancel cancel(SPQgetCancel(conn), SPQfreeCancel);
    REQUIRE(cancel != nullptr);
    REQUIRE(SPQtransactionStatus(conn) == SPQTRANS_IDLE);
    REQUIRE(send_cancel(cancel.get()));
    // A delayed byte may arrive during the first statement; libpq has the same race.
    bool success = false;
    for (int attempt = 0; attempt < 3 && !success; ++attempt) {
        const auto deadline = Clock::now() + std::chrono::seconds(3);
        REQUIRE(SPQsendQuery(conn, "SELECT 1") == 1);
        spqtest::Result r(next(conn, deadline));
        REQUIRE(r.r != nullptr);
        success = SPQresultStatus(r) == SPGRES_TUPLES_OK;
        if (success) one(r); else fatal(r);
        drained(conn, deadline);
    }
    REQUIRE(success);
    healthy(conn);
    healthy(conn);
}

TEST_CASE("cancel: null object") {
    spqtest::Cluster cluster("cancel-null");
    CHECK(SPQgetCancel(nullptr) == nullptr);
    spqtest::Conn failed(cluster, "dbname=app user=alice invalid_cancel_option=1");
    REQUIRE(failed.c != nullptr);
    REQUIRE(SPQstatus(failed) == SPQ_CONNECTION_BAD);
    CHECK(SPQgetCancel(failed) == nullptr);
    const char message[] = "PQcancel() -- no cancel object supplied";
    for (int capacity : {1, 8, static_cast<int>(sizeof message), static_cast<int>(sizeof message) + 5, 0, -1}) {
        char buffer[64];
        std::memset(buffer, '#', sizeof buffer);
        errno = ERANGE;
        const int rc = SPQcancel(nullptr, buffer + 1, capacity);
        const int saved = errno;
        CHECK(rc == 0);
        CHECK(saved == ERANGE);
        const int length = capacity > 0 ? std::min(capacity - 1, static_cast<int>(sizeof message) - 1) : 0;
        if (capacity > 0) {
            CHECK(std::memcmp(buffer + 1, message, length) == 0);
            CHECK(buffer[1 + length] == 0);
        }
        for (int i = 0; i < static_cast<int>(sizeof buffer); ++i)
            if (capacity <= 0 || i < 1 || i > length + 1) CHECK(buffer[i] == '#');
    }
    for (int capacity : {40, 1, 0, -1}) {
        errno = E2BIG;
        const int rc = SPQcancel(nullptr, nullptr, capacity);
        const int saved = errno;
        CHECK(rc == 0);
        CHECK(saved == E2BIG);
    }
}

TEST_CASE("cancel: after finish") {
    spqtest::Cluster cluster("cancel-finished");
    spqtest::Conn conn(cluster);
    Cancel cancel(SPQgetCancel(conn), SPQfreeCancel);
    REQUIRE(cancel != nullptr);
    Signals signals(SIGPIPE);
    signals.install(on_pipe, false);
    pipe_seen = 0;
    SPQfinish(conn);
    conn.c = nullptr;
    CHECK(send_cancel(cancel.get()));
    spqtest::Conn concurrent(cluster);
    Cancel other(SPQgetCancel(concurrent), SPQfreeCancel);
    REQUIRE(other != nullptr);
    std::atomic<bool> start{false}, entered{false};
    bool ok = true;
    Joined sender{std::thread([&] {
        while (!start.load(std::memory_order_acquire)) std::this_thread::yield();
        entered.store(true, std::memory_order_release);
        for (int i = 0; i < 4096; ++i) if (!send_cancel(other.get())) ok = false;
    })};
    start.store(true, std::memory_order_release);
    while (!entered.load(std::memory_order_acquire)) std::this_thread::yield();
    SPQfinish(concurrent);
    concurrent.c = nullptr;
    sender.thread.join();
    CHECK(ok);
    CHECK(send_cancel(other.get()));
    CHECK(pipe_seen == 0);
}

TEST_CASE("cancel: free null") {
    spqtest::Cluster cluster("cancel-free-null");
    spqtest::Conn conn(cluster);
    Cancel cancel(SPQgetCancel(conn), SPQfreeCancel);
    REQUIRE(cancel != nullptr);
    SPQfreeCancel(nullptr);
    cancel.reset();
    healthy(conn);
}
