#include <cerrno>
#include <chrono>
#include <csignal>
#include <cstring>
#include <ctime>
#include <thread>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"

namespace {
void command(SPGconn *c, const char *sql) {
    spqtest::Result r(SPQexec(c, sql));
    REQUIRE(r.r != nullptr);
    INFO(sql);
    REQUIRE(SPQresultStatus(r) == SPGRES_COMMAND_OK);
}
void notification(const SPGnotify *n, int sender, const char *payload) {
    REQUIRE(n != nullptr);
    REQUIRE(n->relname != nullptr);
    REQUIRE(n->extra != nullptr);
    CHECK(std::strcmp(n->relname, "ch") == 0);
    CHECK(std::strcmp(n->extra, payload) == 0);
    CHECK(n->be_pid == sender);
    CHECK(n->next == nullptr);
    CHECK(n->relname == reinterpret_cast<const char *>(n) + sizeof(*n));
    CHECK(n->extra == n->relname + std::strlen("ch") + 1);
}
struct NoticeCapture {
    std::string text;
    SPQExecStatusType status = SPGRES_EMPTY_QUERY;
    std::thread::id thread;
    void *arg = nullptr;
    int count = 0;
    bool returned = true, before_return = false, failed = false;
};
void receive_notice(void *arg, const SPGresult *r) noexcept {
    auto &c = *static_cast<NoticeCapture *>(arg);
    ++c.count;
    try {
        c.text = SPQresultErrorMessage(r);
        c.status = SPQresultStatus(r);
        c.thread = std::this_thread::get_id();
        c.arg = arg;
        c.before_return = !c.returned;
    } catch (...) { c.failed = true; }
}
volatile sig_atomic_t interrupted = 0;
void interrupt_poll(int) { interrupted = 1; }
}

TEST_CASE("notify: delivery") {
    spqtest::Cluster cluster("notify-delivery");
    spqtest::Conn a(cluster), b(cluster);
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    const int sender = SPQbackendPID(b);
    REQUIRE(sender > 0);
    REQUIRE(SPQbackendPID(a) > 0);
    REQUIRE(SPQbackendPID(a) != sender);
    command(a, "LISTEN ch");
    command(b, "NOTIFY ch, 'payload'");
    REQUIRE(spqtest::wait_readable(a));
    CHECK(SPQnotifies(a) == nullptr);
    CHECK(spqtest::is_readable(a));
    REQUIRE(SPQconsumeInput(a) == 1);
    SPGnotify *first = SPQnotifies(a);
    notification(first, sender, "payload");
    CHECK(SPQnotifies(a) == nullptr);
    SPQfreemem(first);

    command(b, "NOTIFY ch, 'owned'");
    REQUIRE(spqtest::wait_readable(a));
    REQUIRE(SPQconsumeInput(a) == 1);
    SPGnotify *owned = SPQnotifies(a);
    notification(owned, sender, "owned");
    CHECK(SPQnotifies(a) == nullptr);
    command(a, "UNLISTEN ch");
    notification(owned, sender, "owned");
    SPQfinish(a.c);
    a.c = nullptr;
    notification(owned, sender, "owned");
    SPQfreeNotify(owned);
}

TEST_CASE("notify: socket poll") {
    spqtest::Cluster cluster("notify-poll");
    spqtest::Conn a(cluster), b(cluster);
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    const int fd = SPQsocket(a);
    REQUIRE(fd >= 0);
    CHECK(SPQsocketPoll(fd, 0, 0, 0) == 0);
    CHECK(SPQsocketPoll(-1, 0, 0, -1) == 0);
    CHECK(SPQsocketPoll(fd, 0, 1, 0) > 0);
    CHECK(SPQsocketPoll(fd, 0, -7, SPQgetCurrentTimeUSec() - 1000000) > 0);
    CHECK(SPQsocketPoll(fd, 0, 1, -2) > 0);
    REQUIRE_FALSE(spqtest::is_readable(a));
    const spg_usec_time_t before = SPQgetCurrentTimeUSec();
    const int rc = SPQsocketPoll(fd, 1, 0, before + 50000);
    const spg_usec_time_t elapsed = SPQgetCurrentTimeUSec() - before;
    CHECK(rc == 0);
    CHECK(elapsed >= 40000);

    command(a, "LISTEN ch");
    command(b, "NOTIFY ch, 'poll'");
    REQUIRE(spqtest::wait_readable(a));
    CHECK(SPQsocketPoll(fd, 1, 0, -1) > 0);
    REQUIRE(SPQconsumeInput(a) == 1);
    SPGnotify *n = SPQnotifies(a);
    notification(n, SPQbackendPID(b), "poll");
    SPQfreemem(n);
    CHECK(SPQnotifies(a) == nullptr);
    CHECK(SPQsocketPoll(-1, 1, 0, 0) == 0);
    int pipefd[2];
    REQUIRE(pipe(pipefd) == 0);
    const int closed = pipefd[0];
    const int close_rc = close(closed);
    const int closed_poll = SPQsocketPoll(closed, 1, 0, 0);
    REQUIRE(close_rc == 0);
    CHECK(closed_poll > 0);
    CHECK(close(pipefd[1]) == 0);
}

TEST_CASE("notify: current time") {
    spqtest::Cluster cluster("notify-time");
    const time_t before = std::time(nullptr);
    const spg_usec_time_t now = SPQgetCurrentTimeUSec();
    const time_t after = std::time(nullptr);
    REQUIRE(before != static_cast<time_t>(-1));
    REQUIRE(after != static_cast<time_t>(-1));
    CHECK(now > 0);
    CHECK(now >= static_cast<spg_usec_time_t>(before) * 1000000 - 1000000);
    CHECK(now <= static_cast<spg_usec_time_t>(after) * 1000000 + 1000000);
}

TEST_CASE("notify: null") {
    spqtest::Cluster cluster("notify-null");
    CHECK(SPQnotifies(nullptr) == nullptr);
    spqtest::Conn bad(cluster, "port=invalid");
    REQUIRE(bad.c != nullptr);
    REQUIRE(SPQstatus(bad) == SPQ_CONNECTION_BAD);
    CHECK(SPQnotifies(bad) == nullptr);
}

TEST_CASE("notify: buffered notice") {
    spqtest::Cluster cluster("notify-notice");
    NoticeCapture capture;
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    SPQsetNoticeReceiver(conn, receive_notice, &capture);
    REQUIRE(SPQsendQuery(conn, "DO $$ BEGIN RAISE NOTICE 'notify_buffered'; END $$") == 1);
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
    while (capture.count == 0) {
        REQUIRE(std::chrono::steady_clock::now() < deadline);
        REQUIRE(spqtest::wait_readable(conn, 1000));
        const int count = capture.count;
        REQUIRE(SPQconsumeInput(conn) == 1);
        REQUIRE(capture.count == count);
        capture.returned = false;
        SPGnotify *n = SPQnotifies(conn);
        capture.returned = true;
        CHECK(n == nullptr);
        SPQfreemem(n);
    }
    CHECK_FALSE(capture.failed);
    CHECK(capture.count == 1);
    CHECK(capture.text == "NOTICE:  notify_buffered\n");
    CHECK(capture.status == SPGRES_NONFATAL_ERROR);
    CHECK(capture.arg == &capture);
    CHECK((capture.thread == std::this_thread::get_id()));
    CHECK(capture.before_return);
    spqtest::Result r(SPQgetResult(conn));
    REQUIRE(r.r != nullptr);
    CHECK(SPQresultStatus(r) == SPGRES_COMMAND_OK);
    CHECK(SPQgetResult(conn) == nullptr);
    CHECK(SPQnotifies(conn) == nullptr);
    CHECK(capture.count == 1);
}

TEST_CASE("notify: inherited connection") {
    spqtest::Cluster cluster("notify-fork");
    spqtest::Conn a(cluster), b(cluster);
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    const int fd = SPQsocket(a), sender = SPQbackendPID(b);
    REQUIRE(fd >= 0);
    REQUIRE(sender > 0);
    command(a, "LISTEN ch");
    command(b, "NOTIFY ch, 'parent'");
    REQUIRE(spqtest::wait_readable(a));
    REQUIRE(SPQconsumeInput(a) == 1);
    SPGconn *inherited = a.c;
    const pid_t pid = fork();
    if (pid == 0) {
        // Only C/libc paths run after fork; never enter the inherited Go runtime.
        struct sigaction guard{};
        guard.sa_handler = SIG_DFL;
        sigemptyset(&guard.sa_mask);
        if (sigaction(SIGALRM, &guard, nullptr) != 0) _exit(41);
        alarm(10);
        if (SPQnotifies(inherited) != nullptr) _exit(42);
        if (SPQgetCurrentTimeUSec() <= 0) _exit(43);
        if (SPQsocketPoll(fd, 0, 1, 0) <= 0) _exit(44);
        int pipefd[2];
        if (pipe(pipefd) != 0) _exit(45);
        struct sigaction action{}, saved{};
        action.sa_handler = interrupt_poll;
        action.sa_flags = SA_ONSTACK;  // Deliberately omit SA_RESTART.
        sigemptyset(&action.sa_mask);
        if (sigaction(SIGALRM, &action, &saved) != 0) _exit(46);
        interrupted = 0;
        const spg_usec_time_t deadline = SPQgetCurrentTimeUSec() + 3000000;
        alarm(1);
        errno = 0;
        const int rc = SPQsocketPoll(pipefd[0], 1, 0, deadline);
        const int error = errno;
        alarm(0);
        const bool ok = interrupted && rc == -1 && error == EINTR;
        if (sigaction(SIGALRM, &saved, nullptr) != 0) _exit(47);
        alarm(10);
        if (close(pipefd[0]) != 0 || close(pipefd[1]) != 0) _exit(48);
        _exit(ok ? 0 : 49);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    SPGnotify *n = SPQnotifies(a);
    notification(n, sender, "parent");
    SPQfreemem(n);
    CHECK(SPQnotifies(a) == nullptr);
}
