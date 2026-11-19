#include <array>
#include <atomic>
#include <cerrno>
#include <cstring>
#include <thread>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"

namespace {
void command(SPGconn *conn, const char *sql) {
    spqtest::Result result(SPQexec(conn, sql));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_COMMAND_OK);
}

void reported(SPGconn *conn, int id, const char *name) {
    CHECK(SPQclientEncoding(conn) == id);
    const char *value = SPQparameterStatus(conn, "client_encoding");
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, name) == 0);
}

void text(SPGconn *conn, const char *sql, const char *expected, int length) {
    spqtest::Result result(SPQexec(conn, sql));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(result) == 1);
    REQUIRE(SPQnfields(result) == 1);
    REQUIRE(SPQgetisnull(result, 0, 0) == 0);
    REQUIRE(SPQgetlength(result, 0, 0) == length);
    const char *value = SPQgetvalue(result, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::memcmp(value, expected, static_cast<size_t>(length)) == 0);
    if (length == 1)
        CHECK(static_cast<unsigned char>(value[0]) == static_cast<unsigned char>(expected[0]));
    CHECK(value[length] == '\0');
}
}  // namespace

TEST_CASE("encoding: default") {
    spqtest::Cluster cluster("encoding-default");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(SPQclientEncoding(conn) == 6);
    CHECK(SPQclientEncoding(nullptr) == -1);
    SPGconn *bad = SPQconnectdb("not_a_connection_option=1");
    REQUIRE(bad != nullptr);
    CHECK(SPQstatus(bad) == SPQ_CONNECTION_BAD);
    CHECK(SPQclientEncoding(bad) == -1);
    CHECK(SPQsetClientEncoding(bad, "UTF8") == -1);
    SPQfinish(bad);
}

TEST_CASE("encoding: set") {
    spqtest::Cluster cluster("encoding-set");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsetClientEncoding(conn, "LATIN1") == 0);
    reported(conn, 8, "LATIN1");
    text(conn, "SELECT '\xE9'", "\xE9", 1);
    CHECK(SPQsetClientEncoding(conn, "not_an_encoding") == -1);
    reported(conn, 8, "LATIN1");
    CHECK(SPQsetClientEncoding(conn, nullptr) == -1);
    reported(conn, 8, "LATIN1");
    REQUIRE(SPQsetClientEncoding(conn, "UTF8") == 0);
    reported(conn, 6, "UTF8");
    CHECK(SPQsetClientEncoding(nullptr, "UTF8") == -1);
}

TEST_CASE("encoding: names") {
    spqtest::Cluster cluster("encoding-names");
    const char *saved = spg_encoding_to_char(6);
    REQUIRE(saved != nullptr);
    CHECK(std::strcmp(saved, "UTF8") == 0);
    CHECK(spg_encoding_to_char(6) == saved);
    CHECK(std::strcmp(spg_encoding_to_char(8), "LATIN1") == 0);
    CHECK(std::strcmp(spg_encoding_to_char(-1), "") == 0);
    CHECK(std::strcmp(spg_encoding_to_char(64), "") == 0);
    const char *unnamed = spg_encoding_to_char(63);
    CHECK(std::strcmp(unnamed, "") == 0);
    CHECK(spg_encoding_to_char(63) == unnamed);
    CHECK(spg_char_to_encoding("utf8") == 6);
    CHECK(spg_char_to_encoding("utf-8") == 6);
    CHECK(spg_char_to_encoding("not_an_encoding") == -1);
    CHECK(spg_char_to_encoding(nullptr) == -1);
    {
        spqtest::Conn conn(cluster);
        REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
        REQUIRE(SPQsetClientEncoding(conn, "LATIN1") == 0);
        CHECK(spg_encoding_to_char(6) == saved);
        CHECK(std::strcmp(saved, "UTF8") == 0);
    }
    CHECK(spg_encoding_to_char(6) == saved);
    CHECK(std::strcmp(saved, "UTF8") == 0);
}

TEST_CASE("encoding: state and multibyte") {
    spqtest::Cluster cluster("encoding-state");
    spqtest::Conn conn(cluster), peer(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(peer) == SPQ_CONNECTION_OK);
    text(conn, "SELECT '\xC3\xA9'", "\xC3\xA9", 2);
    command(conn, "SET client_encoding = 'LATIN1'");
    reported(conn, 8, "LATIN1");
    reported(peer, 6, "UTF8");
    text(conn, "SELECT '\xE9'", "\xE9", 1);
    text(peer, "SELECT '\xC3\xA9'", "\xC3\xA9", 2);
    REQUIRE(SPQsetClientEncoding(conn, "auto") == 0);
    reported(conn, 6, "UTF8");
    const std::string too_long(101, 'x');
    CHECK(SPQsetClientEncoding(conn, too_long.c_str()) == -1);
    reported(conn, 6, "UTF8");
    command(conn, "SET standard_conforming_strings = off");
    command(conn, "SET client_encoding = 'SJIS'");
    char output[8] = {};
    CHECK(SPQescapeString(output, "\x81\\", 2) == 2);
    CHECK(std::memcmp(output, "\x81\\", 3) == 0);
    REQUIRE(SPQsetClientEncoding(conn, "LATIN1") == 0);
    CHECK(SPQescapeString(output, "\x81\\", 2) == 3);
    CHECK(std::memcmp(output, "\x81\\\\", 4) == 0);
    reported(peer, 6, "UTF8");
}

TEST_CASE("encoding: cache threads") {
    spqtest::Cluster cluster("encoding-cache-threads");
    constexpr size_t count = 8;
    std::atomic<bool> start{false};
    std::array<const char *, count> pointers{};
    std::array<int, count> completed{};
    std::array<std::thread, count> workers;
    for (size_t index = 0; index < count; ++index) {
        workers[index] = std::thread([&, index] {
            while (!start.load(std::memory_order_acquire)) std::this_thread::yield();
            const char *first = spg_encoding_to_char(7);
            pointers[index] = first;
            if (!first || std::strcmp(first, "MULE_INTERNAL") != 0) return;
            for (int iteration = 0; iteration < 100; ++iteration) {
                const char *value = spg_encoding_to_char(7);
                if (value != first || std::strcmp(value, "MULE_INTERNAL") != 0) return;
                ++completed[index];
            }
        });
    }
    start.store(true, std::memory_order_release);
    for (auto &worker : workers) worker.join();
    for (size_t index = 0; index < count; ++index) {
        CHECK(completed[index] == 100);
        CHECK(pointers[index] == pointers[0]);
    }
}

TEST_CASE("encoding: fork") {
    spqtest::Cluster cluster("encoding-fork");
    spqtest::Conn parent(cluster);
    REQUIRE(SPQstatus(parent) == SPQ_CONNECTION_OK);
    const char *cached = spg_encoding_to_char(6);
    REQUIRE(cached != nullptr);
    REQUIRE(std::strcmp(cached, "UTF8") == 0);
    // ID40 (EUC_JIS_2004) is reserved: no parent test primes this slot.
    const pid_t pid = fork();
    if (pid == 0) {
        alarm(10);
        const char *hit = spg_encoding_to_char(6);
        if (hit != cached || std::strcmp(hit, "UTF8") != 0) _exit(11);
        if (SPQclientEncoding(parent) != -1) _exit(12);
        if (SPQsetClientEncoding(parent, "LATIN1") != -1) _exit(13);
        if (spg_char_to_encoding("UTF8") != -1) _exit(14);
        const char *miss = spg_encoding_to_char(40);
        if (!miss || miss[0] != '\0') _exit(15);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    reported(parent, 6, "UTF8");
    text(parent, "SELECT 1", "1", 1);
}
