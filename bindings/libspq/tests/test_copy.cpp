#include <algorithm>
#include <cerrno>
#include <chrono>
#include <cstring>
#include <memory>
#include <string>
#include <thread>
#include <utility>
#include <vector>
#include <sys/wait.h>
#include <unistd.h>
#include "spqtest.h"

namespace {
struct CopyFree {
    void operator()(char *p) const { SPQfreemem(p); }
};
using CopyBuffer = std::unique_ptr<char, CopyFree>;

void command(SPGconn *c, const char *sql) {
    spqtest::Result r(SPQexec(c, sql));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_COMMAND_OK);
}
void scalar(SPGconn *c, const char *sql, const char *expected) {
    spqtest::Result r(SPQexec(c, sql));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(r) == 1);
    REQUIRE(SPQnfields(r) == 1);
    REQUIRE(SPQgetisnull(r, 0, 0) == 0);
    CHECK(std::string(SPQgetvalue(r, 0, 0)) == expected);
}
void start(SPGconn *c, const char *sql, SPQExecStatusType status, int binary = 0) {
    spqtest::Result r(SPQexec(c, sql));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == status);
    REQUIRE(SPQnfields(r) == 2);
    CHECK(SPQbinaryTuples(r) == binary);
    CHECK(SPQfformat(r, 0) == binary);
    CHECK(SPQfformat(r, 1) == binary);
}
void finished(SPGconn *c, const char *tag) {
    spqtest::Result r(SPQgetResult(c));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_COMMAND_OK);
    CHECK(std::string(SPQcmdStatus(r)) == tag);
    CHECK(SPQgetResult(c) == nullptr);
    CHECK(SPQgetResult(c) == nullptr);
}
void failed(SPGconn *c, const char *state, const char *primary) {
    spqtest::Result r(SPQgetResult(c));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_FATAL_ERROR);
    for (const auto &field : std::vector<std::pair<int, const char *>>{
             {'C', state}, {'S', "ERROR"}, {'M', primary}}) {
        const char *value = SPQresultErrorField(r, field.first);
        REQUIRE(value != nullptr);
        CHECK(std::string(value) == field.second);
    }
    REQUIRE(SPQresultErrorMessage(r) != nullptr);
    CHECK(std::string(SPQresultErrorMessage(r)).find(primary) != std::string::npos);
    CHECK(SPQgetResult(c) == nullptr);
    scalar(c, "SELECT count(*) FROM c", "0");
    scalar(c, "SELECT 1", "1");
    CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE);
}
void values(SPGconn *c, const char *table, int count) {
    const std::string sql = std::string("SELECT a,b FROM ") + table + " ORDER BY a";
    spqtest::Result r(SPQexec(c, sql.c_str()));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(r) == count);
    REQUIRE(SPQnfields(r) == 2);
    for (int i = 0; i < count; ++i) {
        CHECK(SPQgetisnull(r, i, 0) == 0);
        CHECK(SPQgetisnull(r, i, 1) == 0);
        CHECK(std::string(SPQgetvalue(r, i, 0)) == std::to_string(i + 1));
        CHECK(std::string(SPQgetvalue(r, i, 1)) == (i == 0 ? "one" : "two"));
    }
}
std::vector<std::string> rows(SPGconn *c, int async) {
    std::vector<std::string> result;
    const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
    for (;;) {
        char sentinel = 'x';
        char *p = &sentinel;
        const int n = SPQgetCopyData(c, &p, async);
        CopyBuffer owned(n > 0 ? p : nullptr);
        if (n > 0) {
            REQUIRE(p != nullptr);
            CHECK(p[n] == '\0');
            result.emplace_back(p, n);
        } else {
            CHECK(p == nullptr);
            if (n == -1) break;
            REQUIRE(n == 0);
            REQUIRE(async != 0);
            REQUIRE(std::chrono::steady_clock::now() < deadline);
            REQUIRE(spqtest::wait_readable(c));
        }
    }
    return result;
}
void two_rows(std::vector<std::string> result) {
    std::sort(result.begin(), result.end());
    CHECK((result == std::vector<std::string>{"1\tone\n", "2\ttwo\n"}));
}
void seed(SPGconn *c) {
    command(c, "CREATE TABLE c (a int4,b text)");
    command(c, "INSERT INTO c VALUES (1,'one'),(2,'two')");
}
}

TEST_CASE("copy: in") {
    spqtest::Cluster cluster("copy-in");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    command(conn, "CREATE TABLE c (a int4,b text)");
    start(conn, "COPY c FROM STDIN", SPGRES_COPY_IN);
    CHECK(SPQputCopyData(conn, nullptr, 7) == 1);
    CHECK(SPQputCopyData(conn, "ignored", 0) == 1);
    CHECK(SPQputCopyData(conn, "ignored", -7) == 1);
    for (const char *part : {"1\ton", "e\n2\t", "two\n"}) {
        std::string borrowed = std::string(part) + "TRAILING GARBAGE";
        REQUIRE(SPQputCopyData(conn, borrowed.data(), std::strlen(part)) == 1);
        std::fill(borrowed.begin(), borrowed.end(), 'x');
    }
    REQUIRE(SPQputCopyEnd(conn, nullptr) == 1);
    finished(conn, "COPY 2");
    values(conn, "c", 2);
    for (int nonblocking : {0, 1}) {
        command(conn, "TRUNCATE c");
        REQUIRE(SPQsetnonblocking(conn, nonblocking) == 0);
        start(conn, "COPY c FROM STDIN", SPGRES_COPY_IN);
        for (int i = 0; i < 130; ++i) {
            char borrowed[] = "1\tone\n";
            REQUIRE(SPQputCopyData(conn, borrowed, 6) == 1);
            std::memset(borrowed, 'x', 6);
        }
        REQUIRE(SPQputCopyEnd(conn, nullptr) == 1);
        REQUIRE(SPQsetnonblocking(conn, 0) == 0);
        finished(conn, "COPY 130");
        scalar(conn, "SELECT count(*) FROM c", "130");
    }
    // Sequential transfer: only the worker touches the connection until join.
    command(conn, "TRUNCATE c");
    start(conn, "COPY c FROM STDIN", SPGRES_COPY_IN);
    int sent = 0, ended = 0;
    std::thread sender([&] {
        sent = SPQputCopyData(conn, "1\tone\n", 6);
        ended = SPQputCopyEnd(conn, nullptr);
    });
    sender.join();
    REQUIRE(sent == 1);
    REQUIRE(ended == 1);
    finished(conn, "COPY 1");
    values(conn, "c", 1);
}

TEST_CASE("copy: in aborted") {
    spqtest::Cluster cluster("copy-aborted");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    command(conn, "CREATE TABLE c (a int4,b text)");
    for (bool empty : {false, true}) {
        start(conn, "COPY c FROM STDIN", SPGRES_COPY_IN);
        REQUIRE(SPQputCopyData(conn, "1\tone\n", 6) == 1);
        char message[] = "stop";
        if (empty) message[0] = '\0';
        REQUIRE(SPQputCopyEnd(conn, message) == 1);
        std::memset(message, 'x', sizeof message);
        failed(conn, "57014", empty ? "COPY from stdin failed: " : "COPY from stdin failed: stop");
    }
}

TEST_CASE("copy: in bad data") {
    spqtest::Cluster cluster("copy-bad-data");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    command(conn, "CREATE TABLE c (a int4,b text)");
    start(conn, "COPY c FROM STDIN", SPGRES_COPY_IN);
    REQUIRE(SPQputCopyData(conn, "1\tone\nbad\tx\n", 12) == 1);
    REQUIRE(SPQputCopyEnd(conn, nullptr) == 1);
    failed(conn, "22P02", "invalid input syntax for type integer: \"bad\"");
}

TEST_CASE("copy: out") {
    spqtest::Cluster cluster("copy-out");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    seed(conn);
    start(conn, "COPY c TO STDOUT", SPGRES_COPY_OUT);
    REQUIRE(SPQsetnonblocking(conn, 1) == 0);
    char *p = nullptr;
    const int n = SPQgetCopyData(conn, &p, 0);
    CopyBuffer retained(n > 0 ? p : nullptr);
    REQUIRE(n == 6);
    REQUIRE(p != nullptr);
    CHECK(p[n] == '\0');
    const std::string first(p, n);
    auto rest = rows(conn, 0);
    rest.push_back(first);
    two_rows(rest);
    REQUIRE(SPQsetnonblocking(conn, 0) == 0);
    finished(conn, "COPY 2");
    scalar(conn, "SELECT 1", "1");
    SPQfinish(conn.c);
    conn.c = nullptr;
    CHECK(std::string(retained.get(), n) == first);
    CHECK(retained.get()[n] == '\0');

    spqtest::Conn binary(cluster);
    REQUIRE(SPQstatus(binary) == SPQ_CONNECTION_OK);
    command(binary, "CREATE TABLE c_binary (a int4,b text)");
    const unsigned char stream[] = {
        'P','G','C','O','P','Y','\n',0xff,'\r','\n',0,
        0,0,0,0, 0,0,0,0,
        0,2, 0,0,0,4, 0,0,0,1, 0,0,0,3, 'o','n','e', 0xff,0xff
    };
    static_assert(sizeof stream == 38, "independent binary COPY fixture");
    start(binary, "COPY c_binary FROM STDIN WITH (FORMAT binary)", SPGRES_COPY_IN, 1);
    REQUIRE(SPQputCopyData(binary, reinterpret_cast<const char *>(stream), sizeof stream) == 1);
    REQUIRE(SPQputCopyEnd(binary, nullptr) == 1);
    finished(binary, "COPY 1");
    values(binary, "c_binary", 1);
    start(binary, "COPY c_binary TO STDOUT WITH (FORMAT binary)", SPGRES_COPY_OUT, 1);
    std::string actual;
    for (const auto &chunk : rows(binary, 0)) actual += chunk;
    CHECK(actual == std::string(reinterpret_cast<const char *>(stream), sizeof stream));
    finished(binary, "COPY 1");
}

TEST_CASE("copy: out async") {
    spqtest::Cluster cluster("copy-out-async");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    seed(conn);
    for (int nonblocking : {0, 1}) {
        REQUIRE(SPQsetnonblocking(conn, nonblocking) == 0);
        REQUIRE(SPQsendQuery(conn, "COPY c TO STDOUT") == 1);
        const auto deadline = std::chrono::steady_clock::now() + std::chrono::seconds(10);
        while (SPQisBusy(conn)) {
            REQUIRE(std::chrono::steady_clock::now() < deadline);
            REQUIRE(spqtest::wait_readable(conn));
            REQUIRE(SPQconsumeInput(conn) == 1);
        }
        spqtest::Result initial(SPQgetResult(conn));
        REQUIRE(initial.r != nullptr);
        REQUIRE(SPQresultStatus(initial) == SPGRES_COPY_OUT);
        REQUIRE(SPQnfields(initial) == 2);
        CHECK(SPQbinaryTuples(initial) == 0);
        CHECK(SPQfformat(initial, 0) == 0);
        CHECK(SPQfformat(initial, 1) == 0);
        two_rows(rows(conn, nonblocking ? -7 : 1));
        REQUIRE(SPQsetnonblocking(conn, 0) == 0);
        finished(conn, "COPY 2");
    }
}

TEST_CASE("copy: wrong state") {
    spqtest::Cluster cluster("copy-wrong-state");
    for (int operation = 0; operation < 3; ++operation) {
        spqtest::Conn idle(cluster);
        REQUIRE(SPQstatus(idle) == SPQ_CONNECTION_OK);
        char sentinel = 'x', *p = &sentinel;
        if (operation == 0) CHECK(SPQputCopyData(idle, "x", 1) == -1);
        if (operation == 1) CHECK(SPQputCopyEnd(idle, nullptr) == -1);
        if (operation == 2) {
            CHECK(SPQgetCopyData(idle, &p, 0) == -2);
            CHECK(p == nullptr);
        }
        CHECK(std::string(SPQerrorMessage(idle)) == "no COPY in progress\n");
    }
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    command(conn, "CREATE TABLE c (a int4,b text)");
    start(conn, "COPY c FROM STDIN", SPGRES_COPY_IN);
    char sentinel = 'x', *p = &sentinel;
    CHECK(SPQgetCopyData(conn, &p, 0) == -2);
    CHECK(p == nullptr);
    REQUIRE(SPQputCopyData(conn, "1\tone\n", 6) == 1);
    REQUIRE(SPQputCopyEnd(conn, nullptr) == 1);
    finished(conn, "COPY 1");
    start(conn, "COPY c TO STDOUT", SPGRES_COPY_OUT);
    CHECK(SPQputCopyData(conn, "x", 1) == -1);
    CHECK(SPQputCopyEnd(conn, nullptr) == -1);
    CHECK(rows(conn, 0) == std::vector<std::string>{"1\tone\n"});
    finished(conn, "COPY 1");
}

TEST_CASE("copy: exec during copy") {
    spqtest::Cluster cluster("copy-exec");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    command(conn, "CREATE TABLE c (a int4,b text)");
    start(conn, "COPY c FROM STDIN", SPGRES_COPY_IN);
    REQUIRE(SPQputCopyData(conn, "1\tone\n", 6) == 1);
    scalar(conn, "SELECT 1", "1");
    CHECK(SPQgetResult(conn) == nullptr);
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_IDLE);
    scalar(conn, "SELECT count(*) FROM c", "0");
    command(conn, "INSERT INTO c VALUES (1,'one'),(2,'two')");
    start(conn, "COPY c TO STDOUT", SPGRES_COPY_OUT);
    scalar(conn, "SELECT 1", "1");
    CHECK(SPQgetResult(conn) == nullptr);
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_IDLE);
    scalar(conn, "SELECT count(*) FROM c", "2");
}

TEST_CASE("copy: null") {
    spqtest::Cluster cluster("copy-null");
    spqtest::Conn conn(cluster);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(SPQputCopyData(nullptr, "x", 1) == -1);
    CHECK(SPQputCopyEnd(nullptr, nullptr) == -1);
    for (int async : {0, 1}) {
        char sentinel = 'x', *p = &sentinel;
        CHECK(SPQgetCopyData(nullptr, &p, async) == -2);
        CHECK(p == nullptr);
        CHECK(SPQgetCopyData(nullptr, nullptr, async) == -2);
        CHECK(SPQgetCopyData(conn, nullptr, async) == -2);
    }
    spqtest::Conn bad(cluster, "port=invalid");
    REQUIRE(bad.c != nullptr);
    REQUIRE(SPQstatus(bad) == SPQ_CONNECTION_BAD);
    CHECK(SPQputCopyData(bad, "x", 1) == -1);
    CHECK(SPQputCopyEnd(bad, nullptr) == -1);
    char sentinel = 'x', *p = &sentinel;
    CHECK(SPQgetCopyData(bad, &p, 0) == -2);
    CHECK(p == nullptr);
    seed(conn);
    start(conn, "COPY c TO STDOUT", SPGRES_COPY_OUT);
    CHECK(SPQgetCopyData(conn, nullptr, 0) == -2);
    CHECK(SPQgetCopyData(conn, nullptr, 1) == -2);
    spqtest::Conn input(cluster);
    REQUIRE(SPQstatus(input) == SPQ_CONNECTION_OK);
    command(input, "CREATE TABLE child_input (a int4,b text)");
    start(input, "COPY child_input FROM STDIN", SPGRES_COPY_IN);
    const pid_t pid = fork();
    if (pid == 0) {
        alarm(10);
        if (SPQputCopyData(input, "1\tone\n", 6) != -1) _exit(11);
        if (SPQputCopyEnd(input, nullptr) != -1) _exit(12);
        char local = 'x', *out = &local;
        if (SPQgetCopyData(conn, &out, 0) != -2 || out != nullptr) _exit(13);
        out = &local;
        if (SPQgetCopyData(conn, &out, 1) != -2 || out != nullptr) _exit(14);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    REQUIRE(WEXITSTATUS(status) == 0);
    two_rows(rows(conn, 0));
    finished(conn, "COPY 2");
    REQUIRE(SPQputCopyData(input, "1\tone\n", 6) == 1);
    REQUIRE(SPQputCopyEnd(input, nullptr) == 1);
    finished(input, "COPY 1");
    scalar(conn, "SELECT 1", "1");
    scalar(input, "SELECT count(*) FROM child_input", "1");
}
