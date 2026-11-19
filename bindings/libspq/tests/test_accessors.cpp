#include <atomic>
#include <cerrno>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <thread>
#include <vector>
#include <sys/wait.h>
#include <unistd.h>
#include "spqtest.h"

namespace {
struct StderrCapture {
    FILE *file = std::tmpfile();
    int saved = -1;
    StderrCapture() {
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
        char buf[256];
        size_t n;
        while ((n = std::fread(buf, 1, sizeof buf, file))) s.append(buf, n);
        return s;
    }
    ~StderrCapture() {
        std::fflush(stderr);
        if (saved >= 0) { dup2(saved, STDERR_FILENO); close(saved); }
        if (file) std::fclose(file);
    }
};
SPGresult *query(SPGconn *c, const char *sql, SPQExecStatusType status = SPGRES_TUPLES_OK) {
    REQUIRE(SPQsendQuery(c, sql) == 1);
    SPGresult *r = SPQgetResult(c);
    REQUIRE(r != nullptr);
    REQUIRE(SPQresultStatus(r) == status);
    REQUIRE(SPQgetResult(c) == nullptr);
    return r;
}
void invalid_field(SPGresult *r, int i) {
    CHECK(SPQfname(r, i) == nullptr);
    CHECK(SPQftable(r, i) == 0);
    CHECK(SPQftablecol(r, i) == 0);
    CHECK(SPQfformat(r, i) == 0);
    CHECK(SPQftype(r, i) == 0);
    CHECK(SPQfsize(r, i) == 0);
    CHECK(SPQfmod(r, i) == 0);
}
}

TEST_CASE("accessors: fields") {
    spqtest::Cluster cluster("accessors-fields");
    spqtest::Conn conn(cluster);
    spqtest::Result created(query(conn, "CREATE TABLE fields (id integer, name text)", SPGRES_COMMAND_OK));
    spqtest::Result r(query(conn, "SELECT id, name AS \"Mixed\", 1 AS \"a\"\"b\", id, 2 AS \"aB\", 3 AS \"Ä\", 4 AS \"ä\" FROM fields"));
    CHECK(std::strcmp(SPQfname(r, 0), "id") == 0);
    CHECK(std::strcmp(SPQfname(r, 1), "Mixed") == 0);
    CHECK(SPQftable(r, 0) != 0);
    CHECK(SPQftable(r, 0) == SPQftable(r, 1));
    CHECK(SPQftable(r, 2) == 0);
    CHECK(SPQftablecol(r, 0) == 1);
    CHECK(SPQftablecol(r, 1) == 2);
    CHECK(SPQftype(r, 0) == 23);
    CHECK(SPQftype(r, 1) == 25);
    CHECK(SPQfsize(r, 0) == 4);
    CHECK(SPQfsize(r, 1) == -1);
    CHECK(SPQfmod(r, 0) == -1);
    CHECK(SPQfmod(r, 1) == -1);
    CHECK(SPQfformat(r, 0) == 0);
    CHECK(SPQbinaryTuples(r) == 0);
    CHECK(SPQnparams(r) == 0);
    const char *names[] = {"id", "ID", "i\"d", "\"Mixed\"", "\"Mixed", "Mixed", "mixed", "\"a\"\"b\"", "A\"B\"", "Ä", "ä", " id", "missing", "", nullptr};
    const int expected[] = {0, 0, 0, 1, 1, -1, -1, 2, 4, 5, 6, -1, -1, -1, -1};
    for (size_t i = 0; i < sizeof expected / sizeof *expected; ++i)
        CHECK(SPQfnumber(r, names[i]) == expected[i]);
    StderrCapture capture;
    invalid_field(r, -1);
    invalid_field(r, 7);
    invalid_field(created, 0);
    CHECK(SPQparamtype(r, -1) == 0);
    CHECK(SPQparamtype(r, 0) == 0);
    CHECK(SPQfnumber(created, "id") == -1);
    std::string expectedNotices;
    for (int i = 0; i < 7; ++i) expectedNotices += "column number -1 is out of range 0..6\n";
    for (int i = 0; i < 7; ++i) expectedNotices += "column number 7 is out of range 0..6\n";
    for (int i = 0; i < 7; ++i) expectedNotices += "column number 0 is out of range 0..-1\n";
    expectedNotices += "parameter number -1 is out of range 0..-1\nparameter number 0 is out of range 0..-1\n";
    CHECK(capture.text() == expectedNotices);
}

TEST_CASE("accessors: command tuples") {
    spqtest::Cluster cluster("accessors-counts");
    spqtest::Conn conn(cluster);
    const char *sql[] = {"CREATE TABLE counts (id integer)", "INSERT INTO counts VALUES (1),(2)", "UPDATE counts SET id=3 WHERE id=1", "SELECT * FROM counts", "DELETE FROM counts WHERE id=3", "DELETE FROM counts WHERE id=99", "UPDATE counts SET id=4 WHERE id=99", "SELECT * FROM counts WHERE id=99"};
    const char *counts[] = {"", "2", "1", "2", "1", "0", "0", "0"};
    for (int i = 0; i < 8; ++i) {
        spqtest::Result r(query(conn, sql[i], (i == 3 || i == 7) ? SPGRES_TUPLES_OK : SPGRES_COMMAND_OK));
        const char *p = SPQcmdTuples(r);
        REQUIRE(p != nullptr);
        CHECK(std::strcmp(p, counts[i]) == 0);
        CHECK(SPQcmdTuples(r) == p);
        CHECK(SPQoidValue(r) == 0);
    }
}

TEST_CASE("accessors: res status") {
    spqtest::Cluster cluster("accessors-status");
    const char *names[] = {"PGRES_EMPTY_QUERY", "PGRES_COMMAND_OK", "PGRES_TUPLES_OK", "PGRES_COPY_OUT", "PGRES_COPY_IN", "PGRES_BAD_RESPONSE", "PGRES_NONFATAL_ERROR", "PGRES_FATAL_ERROR", "PGRES_COPY_BOTH", "PGRES_SINGLE_TUPLE", "PGRES_PIPELINE_SYNC", "PGRES_PIPELINE_ABORTED", "PGRES_TUPLES_CHUNK"};
    for (int i = 0; i < 13; ++i) {
        const char *p = SPQresStatus(static_cast<SPQExecStatusType>(i));
        CHECK(std::strcmp(p, names[i]) == 0);
        CHECK(SPQresStatus(static_cast<SPQExecStatusType>(i)) == p);
    }
    for (int i : {-1, 13, 1000000})
        CHECK(std::strcmp(SPQresStatus(static_cast<SPQExecStatusType>(i)), "invalid ExecStatusType code") == 0);
}

TEST_CASE("accessors: memory size") {
    spqtest::Cluster cluster("accessors-memory");
    spqtest::Conn conn(cluster);
    spqtest::Result small(query(conn, "SELECT generate_series(1,1) AS id"));
    spqtest::Result large(query(conn, "SELECT generate_series(1,100) AS id"));
    const size_t bytes = SPQresultMemorySize(large);
    CHECK(SPQresultMemorySize(small) > 0);
    CHECK(bytes > SPQresultMemorySize(small));
    const char *name = SPQfname(large, 0);
    const char *count = SPQcmdTuples(large);
    SPQfinish(conn); conn.c = nullptr;
    CHECK(SPQfname(large, 0) == name);
    CHECK(SPQcmdTuples(large) == count);
    CHECK(std::strcmp(name, "id") == 0);
    CHECK(std::strcmp(count, "100") == 0);
    CHECK(SPQresultMemorySize(large) == bytes);
    std::atomic<bool> good{true};
    std::vector<std::thread> readers;
    for (int i = 0; i < 4; ++i) readers.emplace_back([&] {
        for (int j = 0; j < 1000; ++j)
            if (SPQfnumber(large, "ID") != 0 || SPQftype(large, 0) != 23 ||
                SPQfname(large, 0) != name || SPQcmdTuples(large) != count ||
                SPQresultMemorySize(large) != bytes) good = false;
    });
    for (auto &reader : readers) reader.join();
    CHECK(good.load());
    const pid_t pid = fork();
    REQUIRE(pid >= 0);
    if (pid == 0) {
        alarm(10);
        if (SPQfnumber(large, "ID") != 0) _exit(21);
        if (std::strcmp(SPQcmdTuples(large), "100") != 0) _exit(22);
        if (SPQresultMemorySize(large) != bytes || SPQftype(large, 0) != 23) _exit(23);
        SPQclear(large); _exit(0);
    }
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(std::strcmp(SPQcmdTuples(large), "100") == 0);
}

TEST_CASE("accessors: null result") {
    spqtest::Cluster cluster("accessors-null");
    StderrCapture capture;
    invalid_field(nullptr, -1);
    CHECK(SPQbinaryTuples(nullptr) == 0);
    CHECK(SPQnparams(nullptr) == 0);
    CHECK(SPQparamtype(nullptr, 0) == 0);
    CHECK(SPQfnumber(nullptr, "id") == -1);
    CHECK(std::strcmp(SPQcmdTuples(nullptr), "") == 0);
    CHECK(SPQoidValue(nullptr) == 0);
    CHECK(SPQresultMemorySize(nullptr) == 0);
    CHECK(SPQresultStatus(nullptr) == SPGRES_FATAL_ERROR);
    CHECK(SPQntuples(nullptr) == 0);
    CHECK(SPQnfields(nullptr) == 0);
    CHECK(SPQgetvalue(nullptr, 0, 0) == nullptr);
    CHECK(SPQgetlength(nullptr, 0, 0) == 0);
    CHECK(SPQgetisnull(nullptr, 0, 0) == 1);
    CHECK(SPQcmdStatus(nullptr) == nullptr);
    CHECK(std::strcmp(SPQresultErrorMessage(nullptr), "") == 0);
    SPQclear(nullptr);
    CHECK(capture.text().empty());
}

TEST_CASE("accessors: freemem null") {
    spqtest::Cluster cluster("accessors-free");
    SPQfreemem(nullptr);
    void *p = std::malloc(32);
    REQUIRE(p != nullptr);
    std::memset(p, 42, 32);
    SPQfreemem(p);
}
