#include <cerrno>
#include <csignal>
#include <cstring>
#include <initializer_list>
#include <string>
#include <thread>
#include <vector>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"
#include "../spq_int.h"

namespace {
const char *pair_sql = "DO $$ BEGIN RAISE NOTICE 'one'; RAISE NOTICE 'two'; END $$";
const char *third_sql = "DO $$ BEGIN RAISE NOTICE 'three'; END $$";
struct Event { std::string text; char hook; };
struct Capture { std::vector<Event> events; bool failed = false; };
void record(void *arg, const char *text, char hook) noexcept {
    auto &capture = *static_cast<Capture *>(arg);
    try { capture.events.push_back({text, hook}); }
    catch (...) { capture.failed = true; }
}
void receiver_a(void *arg, const SPGresult *r) noexcept {
    record(arg, SPQresultErrorMessage(r), 'a');
}
void receiver_b(void *arg, const SPGresult *r) noexcept {
    record(arg, SPQresultErrorMessage(r), 'b');
}
void processor_a(void *arg, const char *text) noexcept { record(arg, text, 'a'); }
void processor_b(void *arg, const char *text) noexcept { record(arg, text, 'b'); }
void check_events(const Capture &c, std::initializer_list<const char *> texts, char hook = 'a') {
    CHECK_FALSE(c.failed);
    REQUIRE(c.events.size() == texts.size());
    size_t i = 0;
    for (const char *text : texts) {
        CHECK(c.events[i].text == text);
        CHECK(c.events[i].hook == hook);
        ++i;
    }
}
bool equal(const char *actual, const char *expected) {
    return actual && std::strcmp(actual, expected) == 0;
}
bool notice_matches(const SPGresult *r, const char *primary, const char *text) {
    return r && SPQresultStatus(r) == SPGRES_NONFATAL_ERROR &&
        equal(SPQresultErrorMessage(r), text) &&
        equal(SPQresultErrorField(r, SPG_DIAG_MESSAGE_PRIMARY), primary) &&
        equal(SPQresultErrorField(r, SPG_DIAG_SEVERITY), "NOTICE") &&
        equal(SPQresultErrorField(r, SPG_DIAG_SQLSTATE), "00000");
}
void check_notice(SPGresult *r, const char *primary, const char *text) {
    REQUIRE(r != nullptr);
    CHECK(notice_matches(r, primary, text));
    CHECK(r->next == nullptr);
}
void command(SPGconn *c, const char *sql, SPQExecStatusType status = SPGRES_COMMAND_OK) {
    spqtest::Result result(SPQexec(c, sql));
    REQUIRE(result.r != nullptr);
    CHECK(SPQresultStatus(result) == status);
}
void child_timeout(int) { _exit(99); }
}

TEST_CASE("notice queue: null") {
    spqtest::Cluster cluster("notice-queue-null");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(SPQXsetNoticeQueue(nullptr, -3) == 0);
    CHECK(SPQXsetNoticeQueue(nullptr, 0) == 0);
    CHECK(SPQXnextNotice(nullptr) == nullptr);
    CHECK(SPQXnextNotice(conn) == nullptr);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 0);
    CHECK(SPQXsetNoticeQueue(conn, 9) == 1);
    CHECK(SPQXsetNoticeQueue(conn, -7) == 1);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 1);
    CHECK(SPQXsetNoticeQueue(conn, 0) == 1);
    CHECK(SPQXsetNoticeQueue(conn, 0) == 0);
}

TEST_CASE("notice queue: pull") {
    spqtest::Cluster cluster("notice-queue-pull");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Capture capture;
    SPQsetNoticeReceiver(conn, receiver_a, &capture);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 0);
    command(conn, pair_sql);
    check_events(capture, {});
    spqtest::Result one(SPQXnextNotice(conn));
    check_notice(one, "one", "NOTICE:  one\n");
    REQUIRE(conn.c->notices_head != nullptr);
    CHECK(conn.c->notices_head == conn.c->notices_tail);
    spqtest::Result two(SPQXnextNotice(conn));
    check_notice(two, "two", "NOTICE:  two\n");
    CHECK(conn.c->notices_head == nullptr);
    CHECK(conn.c->notices_tail == nullptr);
    CHECK(SPQXnextNotice(conn) == nullptr);
    command(conn, third_sql);
    spqtest::Result three(SPQXnextNotice(conn));
    check_notice(three, "three", "NOTICE:  three\n");
    CHECK(SPQXnextNotice(conn) == nullptr);
    CHECK(conn.c->notices_head == nullptr);
    CHECK(conn.c->notices_tail == nullptr);
    check_events(capture, {});
}

TEST_CASE("notice queue: off again") {
    spqtest::Cluster cluster("notice-queue-off");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Capture a, b;
    SPQsetNoticeReceiver(conn, receiver_a, &a);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 0);
    command(conn, pair_sql);
    command(conn, third_sql);
    SPQsetNoticeReceiver(conn, receiver_b, &b);
    check_events(a, {});
    check_events(b, {});
    CHECK(SPQXsetNoticeQueue(conn, 0) == 1);
    check_events(a, {});
    check_events(b, {});
    spqtest::Result pulled(SPQXnextNotice(conn));
    check_notice(pulled, "one", "NOTICE:  one\n");
    check_events(a, {});
    check_events(b, {});
    command(conn, "SELECT 1", SPGRES_TUPLES_OK);
    check_events(a, {"NOTICE:  two\n", "NOTICE:  three\n"});
    check_events(b, {});
    CHECK(SPQXnextNotice(conn) == nullptr);
    command(conn, "SELECT 1", SPGRES_TUPLES_OK);
    check_events(a, {"NOTICE:  two\n", "NOTICE:  three\n"});
    command(conn, third_sql);
    check_events(b, {"NOTICE:  three\n"}, 'b');
    check_events(a, {"NOTICE:  two\n", "NOTICE:  three\n"});
}

TEST_CASE("notice queue: captured processor") {
    spqtest::Cluster cluster("notice-queue-processor");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Capture a, b;
    // Leave the default receiver installed: it must use the result's processor.
    SPQsetNoticeProcessor(conn, processor_a, &a);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 0);
    command(conn, pair_sql);
    SPQsetNoticeProcessor(conn, processor_b, &b);
    check_events(a, {});
    check_events(b, {});
    CHECK(SPQXsetNoticeQueue(conn, 0) == 1);
    check_events(a, {});
    check_events(b, {});
    command(conn, "SELECT 1", SPGRES_TUPLES_OK);
    check_events(a, {"NOTICE:  one\n", "NOTICE:  two\n"});
    check_events(b, {});
    command(conn, third_sql);
    check_events(a, {"NOTICE:  one\n", "NOTICE:  two\n"});
    check_events(b, {"NOTICE:  three\n"}, 'b');
}

TEST_CASE("notice queue: no input consumption") {
    spqtest::Cluster cluster("notice-queue-input");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Capture capture;
    SPQsetNoticeReceiver(conn, receiver_a, &capture);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 0);
    REQUIRE(SPQsendQuery(conn, third_sql) == 1);
    REQUIRE(spqtest::wait_readable(conn));
    for (int i = 0; i < 3; ++i) CHECK(SPQXnextNotice(conn) == nullptr);
    REQUIRE(SPQconsumeInput(conn) == 1);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    CHECK(SPQresultStatus(result) == SPGRES_COMMAND_OK);
    CHECK(SPQgetResult(conn) == nullptr);
    spqtest::Result notice(SPQXnextNotice(conn));
    check_notice(notice, "three", "NOTICE:  three\n");
    CHECK(SPQXnextNotice(conn) == nullptr);
    check_events(capture, {});
}

TEST_CASE("notice queue: finish frees") {
    spqtest::Cluster cluster("notice-queue-finish");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Capture capture;
    SPQsetNoticeReceiver(conn, receiver_a, &capture);
    int previous = -1;
    bool produced = false;
    std::thread producer([&] {
        previous = SPQXsetNoticeQueue(conn, 1);
        spqtest::Result result(SPQexec(conn, pair_sql));
        produced = result.r && SPQresultStatus(result) == SPGRES_COMMAND_OK;
    });
    producer.join();
    CHECK(previous == 0);
    REQUIRE(produced);
    SPGresult *raw = nullptr;
    std::thread consumer([&] { raw = SPQXnextNotice(conn); });
    consumer.join();
    spqtest::Result pulled(raw);
    check_notice(pulled, "one", "NOTICE:  one\n");
    REQUIRE(conn.c->notices_head != nullptr);
    SUBCASE("finish with queue enabled") {}
    SUBCASE("finish with queue disabled and pending") {
        CHECK(SPQXsetNoticeQueue(conn, 0) == 1);
    }
    SPQfinish(conn);
    conn.c = nullptr;
    check_events(capture, {});
    bool readable = false;
    std::thread reader([&] { readable = notice_matches(pulled, "one", "NOTICE:  one\n"); });
    reader.join();
    CHECK(readable);
}

TEST_CASE("notice queue: inherited C queue") {
    spqtest::Cluster cluster("notice-queue-fork");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    Capture capture;
    SPQsetNoticeReceiver(conn, receiver_a, &capture);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 0);
    command(conn, pair_sql);
    const pid_t pid = fork();
    if (pid == 0) {
        alarm(10);
        if (signal(SIGALRM, child_timeout) == SIG_ERR) _exit(1);
        if (SPQXsetNoticeQueue(conn, 0) != 1) _exit(2);
        if (SPQXsetNoticeQueue(conn, 0) != 0) _exit(3);
        SPGresult *one = SPQXnextNotice(conn);
        if (!notice_matches(one, "one", "NOTICE:  one\n") || one->next) _exit(4);
        SPQclear(one);
        SPGresult *two = SPQXnextNotice(conn);
        if (!notice_matches(two, "two", "NOTICE:  two\n") || two->next) _exit(5);
        SPQclear(two);
        if (SPQXnextNotice(conn) || conn.c->notices_head || conn.c->notices_tail) _exit(6);
        SPQfinish(conn);
        if (!capture.events.empty() || capture.failed) _exit(7);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQXsetNoticeQueue(conn, 1) == 1);
    spqtest::Result one(SPQXnextNotice(conn)), two(SPQXnextNotice(conn));
    check_notice(one, "one", "NOTICE:  one\n");
    check_notice(two, "two", "NOTICE:  two\n");
    CHECK(SPQXnextNotice(conn) == nullptr);
    check_events(capture, {});
}
