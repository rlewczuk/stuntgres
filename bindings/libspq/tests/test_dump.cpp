#include "spqtest.h"
#include <cerrno>
#include <climits>
#include <cstring>
#include <memory>
#include <string>
#include <thread>
#include <vector>
#include <sys/wait.h>
#include <unistd.h>

namespace {
using spqtest::Cluster;
using spqtest::Conn;
using spqtest::Result;
struct DumpFree { void operator()(char *p) const { SPQfreemem(p); } };
using DumpBuffer = std::unique_ptr<char, DumpFree>;
const char *tx_error = "cannot reset or restore the database inside a transaction block\n";
const char *busy_error = "cannot reset, dump or restore the database while a command is in progress\n";
bool command_ok(SPGconn *c, const char *sql, const char *tag) {
    Result r(SPQexec(c, sql));
    return r.r && SPQresultStatus(r) == SPGRES_COMMAND_OK &&
        std::string(SPQcmdStatus(r)) == tag && SPQntuples(r) == 0 && SPQnfields(r) == 0;
}
void command(SPGconn *c, const char *sql, const char *tag) {
    INFO(sql);
    REQUIRE(command_ok(c, sql, tag));
}
bool rows_ok(SPGconn *c, bool original = true, const char *single = "9", const char *text = "keep") {
    Result r(SPQexec(c, "SELECT a,b FROM t ORDER BY a"));
    const int count = original ? 2 : 1;
    if (!r.r || SPQresultStatus(r) != SPGRES_TUPLES_OK || SPQnfields(r) != 2 ||
        SPQntuples(r) != count || std::string(SPQcmdStatus(r)) != "SELECT " + std::to_string(count)) return false;
    for (int i = 0; i < count; ++i) {
        if (SPQgetisnull(r, i, 0) || SPQgetisnull(r, i, 1) ||
            std::string(SPQgetvalue(r, i, 0)) != (original ? (i == 0 ? "1" : "2") : single) ||
            std::string(SPQgetvalue(r, i, 1)) != (original ? (i == 0 ? "one" : "two") : text)) return false;
    }
    return true;
}
void seed(SPGconn *c, bool original = true) {
    command(c, "CREATE TABLE t(a int primary key,b text)", "CREATE TABLE");
    command(c, original ? "INSERT INTO t VALUES(1,'one'),(2,'two')" : "INSERT INTO t VALUES(9,'keep')",
            original ? "INSERT 0 2" : "INSERT 0 1");
}
DumpBuffer dump(SPGconn *c, size_t &length) {
    char *p = nullptr;
    const int rc = SPQXdump(c, &p, &length);
    DumpBuffer owned(p);
    REQUIRE(rc == 1);
    REQUIRE(p != nullptr);
    REQUIRE(length > 0);
    CHECK(length == std::strlen(p));
    CHECK(p[length] == '\0');
    CHECK(std::string(p, length).find("CREATE TABLE") != std::string::npos);
    return owned;
}
void missing(SPGconn *c, const char *table) {
    Result r(SPQexec(c, (std::string("SELECT * FROM ") + table).c_str()));
    REQUIRE(r.r != nullptr);
    CHECK(SPQresultStatus(r) == SPGRES_FATAL_ERROR);
    const char *state = SPQresultErrorField(r, 'C'), *message = SPQresultErrorField(r, 'M');
    REQUIRE(state != nullptr);
    REQUIRE(message != nullptr);
    CHECK(std::string(state) == "42P01");
    CHECK(std::string(message) == std::string("relation \"") + table + "\" does not exist");
}
void dump_failure(SPGconn *c, const char *message = nullptr) {
    char sentinel = '#', *p = &sentinel;
    size_t n = 99;
    CHECK(SPQXdump(c, &p, &n) == 0);
    CHECK(p == nullptr);
    CHECK(n == 0);
    if (message) { const std::string error = SPQerrorMessage(c); CHECK(error == message); }
}
void restore_failure(SPGconn *c, const char *data, size_t n, const char *message) {
    CHECK(SPQXrestore(c, data, n) == 0);
    const std::string error = SPQerrorMessage(c);
    CHECK(error == message);
}
bool scalar_one(SPGresult *r, const char *expected) {
    return r && SPQresultStatus(r) == SPGRES_TUPLES_OK && SPQntuples(r) == 1 &&
        SPQnfields(r) == 1 && std::string(SPQcmdStatus(r)) == "SELECT 1" &&
        !SPQgetisnull(r, 0, 0) && std::string(SPQgetvalue(r, 0, 0)) == expected;
}
bool threaded_roundtrip(const Cluster &cluster, const char *insert, const char *value) {
    Conn source(cluster), target(cluster, "dbname=target user=alice");
    if (SPQstatus(source) != SPQ_CONNECTION_OK || SPQstatus(target) != SPQ_CONNECTION_OK ||
        !command_ok(source, "CREATE TABLE t(a int primary key,b text)", "CREATE TABLE") ||
        !command_ok(source, insert, "INSERT 0 1")) return false;
    char *p = nullptr;
    size_t n = 0;
    const int rc = SPQXdump(source, &p, &n);
    DumpBuffer buffer(p);
    return rc == 1 && p && n > 0 && n == std::strlen(p) && p[n] == '\0' &&
        SPQXrestore(target, p, n) == 1 && rows_ok(target, false, value, "worker");
}
}

TEST_CASE("dump: round trip") {
    Cluster source_cluster("dump-source"), target_cluster("dump-target");
    Conn postgres(source_cluster, "dbname=postgres user=alice"), source(source_cluster);
    Conn target(target_cluster), peer(target_cluster), source_peer(source_cluster);
    REQUIRE(SPQstatus(postgres) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(source) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(target) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(peer) == SPQ_CONNECTION_OK);
    command(postgres, "CREATE TABLE marker(v int)", "CREATE TABLE");
    command(postgres, "INSERT INTO marker VALUES(44)", "INSERT 0 1");
    seed(source);
    seed(target, false);
    size_t n = 0, second_n = 0;
    auto first = dump(source, n), second = dump(source, second_n);
    CHECK(first.get() != second.get());
    const std::string saved(second.get(), second_n);
    CHECK(saved.find("marker") == std::string::npos);
    first.get()[0] ^= 1;
    CHECK(std::string(second.get(), second_n) == saved);
    first.reset();
    char *optional = nullptr;
    const int optional_rc = SPQXdump(source, &optional, nullptr);
    DumpBuffer optional_owned(optional);
    REQUIRE(optional_rc == 1);
    REQUIRE(optional != nullptr);
    CHECK(std::string(optional) == saved);
    REQUIRE(SPQXrestore(source, second.get(), second_n) == 1);
    CHECK(rows_ok(source));
    CHECK(rows_ok(source_peer));
    missing(source, "marker");
    SPQfinish(source.c);
    source.c = nullptr;
    REQUIRE(SPQXrestore(target, second.get(), second_n) == 1);
    CHECK(rows_ok(target));
    CHECK(rows_ok(peer));
    missing(target, "marker");
    missing(postgres, "t");
    Result marker(SPQexec(postgres, "SELECT v FROM marker"));
    CHECK(scalar_one(marker, "44"));
    std::vector<char> exact(saved.begin(), saved.end());
    REQUIRE(SPQXrestore(target, exact.data(), exact.size()) == 1);
    CHECK(rows_ok(target));
    CHECK(rows_ok(peer));
    const std::string tail = "\ngarbage;";
    exact.insert(exact.end(), tail.begin(), tail.end());
    REQUIRE(SPQXrestore(target, exact.data(), saved.size()) == 1);
    CHECK(rows_ok(target));
    CHECK(rows_ok(peer));
    CHECK(SPQXrestore(target, exact.data(), exact.size()) == 0);
    const std::string error = SPQerrorMessage(target);
    CHECK(error.find("syntax error") != std::string::npos);
    CHECK(rows_ok(target));
    CHECK(rows_ok(peer));
}

TEST_CASE("dump: invalid restore") {
    Cluster cluster("dump-invalid"), source_cluster("dump-valid-prefix");
    Conn target(cluster), peer(cluster), source(source_cluster);
    seed(target, false);
    seed(source);
    CHECK(SPQXrestore(target, "garbage;", 8) == 0);
    const std::string parse_error = SPQerrorMessage(target);
    CHECK(parse_error.find("syntax error") != std::string::npos);
    CHECK(rows_ok(target, false));
    CHECK(rows_ok(peer, false));
    size_t n = 0;
    auto buffer = dump(source, n);
    const std::string duplicate = std::string(buffer.get(), n) + "\nINSERT INTO t(a,b) VALUES(1,'duplicate');";
    CHECK(SPQXrestore(target, duplicate.data(), duplicate.size()) == 0);
    const std::string replay_error = SPQerrorMessage(target);
    CHECK(replay_error.find("duplicate key value violates unique constraint") != std::string::npos);
    CHECK(rows_ok(target, false));
    CHECK(rows_ok(peer, false));
    command(target, "BEGIN", "BEGIN");
    auto in_transaction = dump(target, n);
    CHECK(SPQXrestore(target, buffer.get(), std::strlen(buffer.get())) == 0);
    const std::string owned_error = SPQerrorMessage(target);
    CHECK(owned_error == tx_error);
    auto clearing = dump(target, n);
    CHECK(std::string(SPQerrorMessage(target)).empty());
    CHECK(owned_error == tx_error);
    command(target, "ROLLBACK", "ROLLBACK");
    CHECK(rows_ok(target, false));
    const std::string repeated_busy = std::string(busy_error) + busy_error;
    for (bool transaction : {false, true}) {
        if (transaction) command(target, "BEGIN", "BEGIN");
        REQUIRE(SPQsendQuery(target, "SELECT 1") == 1);
        dump_failure(target, busy_error);
        restore_failure(target, buffer.get(), std::strlen(buffer.get()), repeated_busy.c_str());
        Result r(SPQgetResult(target));
        CHECK(scalar_one(r, "1"));
        CHECK(SPQgetResult(target) == nullptr);
        if (transaction) {
            restore_failure(target, buffer.get(), std::strlen(buffer.get()), tx_error);
            command(target, "ROLLBACK", "ROLLBACK");
        }
        CHECK(rows_ok(target, false));
        CHECK(rows_ok(peer, false));
    }
}

TEST_CASE("dump: null arguments") {
    Cluster cluster("dump-null");
    Conn c(cluster), peer(cluster);
    dump_failure(nullptr);
    char sentinel = '#', *p = &sentinel;
    size_t n = 99;
    CHECK(SPQXdump(nullptr, &p, nullptr) == 0);
    CHECK(p == nullptr);
    CHECK(SPQXdump(nullptr, nullptr, &n) == 0);
    CHECK(n == 0);
    CHECK(SPQXdump(nullptr, nullptr, nullptr) == 0);
    n = 99;
    CHECK(SPQXdump(c, nullptr, &n) == 0);
    CHECK(n == 0);
    CHECK(SPQXdump(c, nullptr, nullptr) == 0);
    CHECK(SPQXrestore(nullptr, "x", 1) == 0);
    SPGconn *bad = SPQconnectdb("host='unterminated");
    REQUIRE(bad != nullptr);
    struct Finish { SPGconn *c; ~Finish() { SPQfinish(c); } } cleanup{bad};
    REQUIRE(SPQstatus(bad) == SPQ_CONNECTION_BAD);
    dump_failure(bad, "no connection to the server\n");
    restore_failure(bad, "x", 1, "no connection to the server\n");
    for (int variant = 0; variant < 3; ++variant) {
        seed(c, false);
        CHECK(SPQXrestore(c, variant == 2 ? "x" : nullptr, variant == 1 ? 1 : 0) == 1);
        missing(c, "t");
        missing(peer, "t");
    }
    seed(c, false);
    CHECK(SPQXrestore(c, "x", static_cast<size_t>(INT_MAX) + 1) == 0);
    CHECK(rows_ok(c, false));
    CHECK(rows_ok(peer, false));
}

TEST_CASE("dump: fork guards") {
    Cluster cluster("dump-fork");
    Conn c(cluster);
    seed(c, false);
    const int pid = SPQbackendPID(c), socket = SPQsocket(c);
    const pid_t child = fork();
    REQUIRE(child >= 0);
    if (child == 0) {
        alarm(10);
        char sentinel = '#', *p = &sentinel;
        size_t n = 99;
        if (SPQXdump(c, &p, &n) != 0 || p != nullptr || n != 0) _exit(1);
        if (SPQXrestore(c, "x", 1) != 0) _exit(2);
        _exit(0);
    }
    int status = 0;
    pid_t waited;
    do { waited = waitpid(child, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == child);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK);
    CHECK(SPQbackendPID(c) == pid);
    CHECK(SPQsocket(c) == socket);
    CHECK(rows_ok(c, false));
}

TEST_CASE("dump: thread ownership") {
    Cluster a("dump-thread-a"), b("dump-thread-b"), moved_cluster("dump-thread-move");
    bool a_ok = false, b_ok = false;
    std::thread first([&] { a_ok = threaded_roundtrip(a, "INSERT INTO t VALUES(31,'worker')", "31"); });
    std::thread second([&] { b_ok = threaded_roundtrip(b, "INSERT INTO t VALUES(72,'worker')", "72"); });
    first.join();
    second.join();
    CHECK(a_ok);
    CHECK(b_ok);
    Conn moved(moved_cluster), target(moved_cluster, "dbname=target user=alice");
    seed(moved);
    char *p = nullptr;
    size_t n = 0;
    bool moved_ok = false;
    std::thread receiver([&] {
        const int rc = SPQXdump(moved, &p, &n);
        moved_ok = rc == 1 && p && n > 0 && n == std::strlen(p) && p[n] == '\0' && rows_ok(moved);
    });
    receiver.join();
    DumpBuffer transferred(p);
    REQUIRE(moved_ok);
    CHECK(rows_ok(moved));
    REQUIRE(SPQXrestore(target, transferred.get(), n) == 1);
    CHECK(rows_ok(target));
}
