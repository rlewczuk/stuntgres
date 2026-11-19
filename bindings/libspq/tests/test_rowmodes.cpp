#include <cerrno>
#include <climits>
#include <cstring>
#include <thread>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"

namespace {
void shape(SPGresult *r, SPQExecStatusType status, int rows, int fields = 1) {
    REQUIRE(r != nullptr);
    REQUIRE(SPQresultStatus(r) == status);
    REQUIRE(SPQntuples(r) == rows);
    REQUIRE(SPQnfields(r) == fields);
    CHECK(SPQresultMemorySize(r) > 0);
}
void metadata(SPGresult *r, int binary = 0, int fields = 1) {
    CHECK(SPQbinaryTuples(r) == binary);
    for (int f = 0; f < fields; ++f) {
        REQUIRE(SPQfname(r, f) != nullptr);
        CHECK(std::strcmp(SPQfname(r, f), fields == 1 ? "generate_series" : (f == 0 ? "n" : "z")) == 0);
        CHECK(SPQftype(r, f) == 23);
        CHECK(SPQfsize(r, f) == 4);
        CHECK(SPQfmod(r, f) == -1);
        CHECK(SPQftable(r, f) == 0);
        CHECK(SPQftablecol(r, f) == 0);
        CHECK(SPQfformat(r, f) == binary);
    }
}
void value(SPGresult *r, int row, const char *expected) {
    REQUIRE(SPQgetvalue(r, row, 0) != nullptr);
    CHECK(SPQgetisnull(r, row, 0) == 0);
    CHECK(SPQgetlength(r, row, 0) == static_cast<int>(std::strlen(expected)));
    CHECK(std::strcmp(SPQgetvalue(r, row, 0), expected) == 0);
}
void part(SPGresult *r, SPQExecStatusType status, int rows, const char *tag) {
    shape(r, status, rows);
    metadata(r);
    REQUIRE(SPQcmdStatus(r) != nullptr);
    CHECK(std::strcmp(SPQcmdStatus(r), tag) == 0);
}
void done(SPGconn *c) {
    spqtest::Result end(SPQgetResult(c)), again(SPQgetResult(c));
    REQUIRE(end.r == nullptr);
    REQUIRE(again.r == nullptr);
}
void reuse(SPGconn *c) {
    spqtest::Result r(SPQexec(c, "SELECT 9"));
    shape(r, SPGRES_TUPLES_OK, 1);
    value(r, 0, "9");
    done(c);
}
void completion(SPGconn *c, const char *tag) {
    spqtest::Result r(SPQgetResult(c));
    part(r, SPGRES_TUPLES_OK, 0, tag);
    done(c);
}
}

TEST_CASE("rowmodes: single row") {
    spqtest::Cluster cluster("rowmodes-single");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(c, "SELECT generate_series(1,3)") == 1);
    REQUIRE(SPQsetSingleRowMode(c) == 1);
    spqtest::Result first(SPQgetResult(c));
    part(first, SPGRES_SINGLE_TUPLE, 1, "");
    value(first, 0, "1");
    const char *bytes = SPQgetvalue(first, 0, 0), *name = SPQfname(first, 0);
    for (const char *s : {"2", "3"}) {
        spqtest::Result r(SPQgetResult(c));
        part(r, SPGRES_SINGLE_TUPLE, 1, "");
        value(r, 0, s);
    }
    completion(c, "SELECT 3");
    reuse(c);
    SPQfinish(c.c);
    c.c = nullptr;
    CHECK(SPQgetvalue(first, 0, 0) == bytes);
    CHECK(SPQfname(first, 0) == name);
    CHECK(std::strcmp(bytes, "1") == 0);
    metadata(first);
}

TEST_CASE("rowmodes: chunked") {
    spqtest::Cluster cluster("rowmodes-chunked");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(c, "SELECT generate_series(1,5)") == 1);
    REQUIRE(SPQsetChunkedRowsMode(c, 2) == 1);
    for (int i = 0; i < 3; ++i) {
        spqtest::Result r(SPQgetResult(c));
        part(r, SPGRES_TUPLES_CHUNK, i == 2 ? 1 : 2, i == 2 ? "SELECT 5" : "");
        value(r, 0, i == 0 ? "1" : (i == 1 ? "3" : "5"));
        if (i < 2) value(r, 1, i == 0 ? "2" : "4");
    }
    completion(c, "");
    REQUIRE(SPQsendQuery(c, "SELECT generate_series(1,4)") == 1);
    REQUIRE(SPQsetChunkedRowsMode(c, 2) == 1);
    for (int i = 0; i < 2; ++i) {
        spqtest::Result r(SPQgetResult(c));
        part(r, SPGRES_TUPLES_CHUNK, 2, "");
        value(r, 0, i == 0 ? "1" : "3");
        value(r, 1, i == 0 ? "2" : "4");
    }
    completion(c, "SELECT 4");
    REQUIRE(SPQsendQuery(c, "SELECT generate_series(1,0)") == 1);
    REQUIRE(SPQsetChunkedRowsMode(c, 2) == 1);
    completion(c, "SELECT 0");
    reuse(c);
}

TEST_CASE("rowmodes: only right after send") {
    spqtest::Cluster cluster("rowmodes-eligibility");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    CHECK(SPQsetSingleRowMode(c) == 0);
    CHECK(SPQsetChunkedRowsMode(c, 2) == 0);
    for (int replace = 0; replace < 2; ++replace) {
        REQUIRE(SPQsendQuery(c, "SELECT generate_series(1,3)") == 1);
        REQUIRE(SPQsetSingleRowMode(c) == 1);
        for (int n : {0, -1, INT_MIN}) CHECK(SPQsetChunkedRowsMode(c, n) == 0);
        if (replace) {
            CHECK(SPQsetChunkedRowsMode(c, 2) == 1);
            CHECK(SPQsetSingleRowMode(c) == 1);
        }
        for (const char *s : {"1", "2", "3"}) {
            spqtest::Result r(SPQgetResult(c));
            part(r, SPGRES_SINGLE_TUPLE, 1, "");
            value(r, 0, s);
            CHECK(SPQsetSingleRowMode(c) == 0);
            CHECK(SPQsetChunkedRowsMode(c, 2) == 0);
        }
        completion(c, "SELECT 3");
    }
    REQUIRE(SPQsendQuery(c, "SELECT generate_series(1,3)") == 1);
    spqtest::Result ordinary(SPQgetResult(c));
    part(ordinary, SPGRES_TUPLES_OK, 3, "SELECT 3");
    value(ordinary, 0, "1"); value(ordinary, 1, "2"); value(ordinary, 2, "3");
    done(c);
}

TEST_CASE("rowmodes: null") {
    spqtest::Cluster cluster("rowmodes-null");
    CHECK(SPQsetSingleRowMode(nullptr) == 0);
    for (int n : {2, 0, -1, INT_MIN}) CHECK(SPQsetChunkedRowsMode(nullptr, n) == 0);
}

TEST_CASE("rowmodes: extended and prepared") {
    spqtest::Cluster cluster("rowmodes-extended");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const char *sql = "SELECT generate_series(1,$1::int4)", *args[]{"3"};
    REQUIRE(SPQsendQueryParams(c, sql, 1, nullptr, args, nullptr, nullptr, 0) == 1);
    REQUIRE(SPQsetSingleRowMode(c) == 1);
    for (const char *s : {"1", "2", "3"}) {
        spqtest::Result r(SPQgetResult(c));
        part(r, SPGRES_SINGLE_TUPLE, 1, ""); value(r, 0, s);
    }
    completion(c, "SELECT 3");
    REQUIRE(SPQsendPrepare(c, "series", sql, 0, nullptr) == 1);
    CHECK(SPQsetSingleRowMode(c) == 0);
    CHECK(SPQsetChunkedRowsMode(c, 2) == 0);
    { spqtest::Result r(SPQgetResult(c)); shape(r, SPGRES_COMMAND_OK, 0, 0); }
    done(c);
    REQUIRE(SPQsendQueryPrepared(c, "series", 1, args, nullptr, nullptr, 0) == 1);
    REQUIRE(SPQsetChunkedRowsMode(c, 2) == 1);
    {
        spqtest::Result r(SPQgetResult(c));
        part(r, SPGRES_TUPLES_CHUNK, 2, ""); value(r, 0, "1"); value(r, 1, "2");
    }
    {
        spqtest::Result r(SPQgetResult(c));
        part(r, SPGRES_TUPLES_CHUNK, 1, "SELECT 3"); value(r, 0, "3");
    }
    completion(c, "");
    reuse(c);
}

TEST_CASE("rowmodes: binary null lifetime") {
    spqtest::Cluster cluster("rowmodes-binary");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const char expected[]{0, 0, 0, 42}, *args[]{expected, nullptr};
    const SPQOid types[]{23, 23};
    const int lengths[]{4, 0}, formats[]{1, 1};
    REQUIRE(SPQsendQueryParams(c, "SELECT $1::int4 AS n, $2::int4 AS z", 2,
                              types, args, lengths, formats, 1) == 1);
    REQUIRE(SPQsetChunkedRowsMode(c, 2) == 1);
    spqtest::Result retained(SPQgetResult(c));
    shape(retained, SPGRES_TUPLES_CHUNK, 1, 2); metadata(retained, 1, 2);
    const char *bytes = SPQgetvalue(retained, 0, 0), *name = SPQfname(retained, 0);
    REQUIRE(bytes != nullptr);
    CHECK(SPQgetisnull(retained, 0, 0) == 0);
    CHECK(SPQgetlength(retained, 0, 0) == 4);
    CHECK(std::memcmp(bytes, expected, 4) == 0);
    CHECK(bytes[4] == 0);
    {
        spqtest::Result r(SPQgetResult(c));
        shape(r, SPGRES_TUPLES_OK, 0, 2); metadata(r, 1, 2);
    }
    done(c);
    reuse(c);
    SPQfinish(c.c); c.c = nullptr;
    CHECK(SPQgetvalue(retained, 0, 0) == bytes);
    CHECK(SPQfname(retained, 0) == name);
    CHECK(std::strcmp(name, "n") == 0);
    CHECK(std::memcmp(bytes, expected, 4) == 0);
    CHECK(bytes[4] == 0);
    REQUIRE(SPQgetvalue(retained, 0, 1) != nullptr);
    CHECK(SPQgetisnull(retained, 0, 1) == 1);
    CHECK(SPQgetlength(retained, 0, 1) == 0);
    CHECK(SPQgetvalue(retained, 0, 1)[0] == 0);
}

TEST_CASE("rowmodes: error drain") {
    spqtest::Cluster cluster("rowmodes-error");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    for (bool single : {true, false}) {
        REQUIRE(SPQsendQuery(c, "SELECT 1/(3-g) FROM generate_series(1,5) g") == 1);
        REQUIRE((single ? SPQsetSingleRowMode(c) : SPQsetChunkedRowsMode(c, 3)) == 1);
        if (single) for (const char *s : {"0", "1"}) {
            spqtest::Result r(SPQgetResult(c));
            shape(r, SPGRES_SINGLE_TUPLE, 1); value(r, 0, s);
        }
        {
            spqtest::Result r(SPQgetResult(c));
            shape(r, SPGRES_FATAL_ERROR, 0, 0);
            REQUIRE(SPQresultErrorField(r, 'C') != nullptr);
            REQUIRE(SPQresultErrorField(r, 'M') != nullptr);
            CHECK(std::strcmp(SPQresultErrorField(r, 'C'), "22012") == 0);
            CHECK(std::strcmp(SPQresultErrorField(r, 'M'), "division by zero") == 0);
        }
        done(c); reuse(c);
    }
}

TEST_CASE("rowmodes: fork guard") {
    spqtest::Cluster cluster("rowmodes-fork");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const pid_t child = fork();
    REQUIRE(child >= 0);
    if (child == 0) {
        alarm(10);
        if (SPQsetSingleRowMode(c.c) != 0) _exit(1);
        if (SPQsetChunkedRowsMode(c.c, 2) != 0) _exit(2);
        if (SPQsetChunkedRowsMode(c.c, INT_MIN) != 0) _exit(3);
        _exit(0);
    }
    int status = 0;
    pid_t waited;
    do { waited = waitpid(child, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == child);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    reuse(c);
}

TEST_CASE("rowmodes: independent threads") {
    spqtest::Cluster cluster("rowmodes-threads");
    spqtest::Conn a(cluster), b(cluster);
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    bool ok[2]{false, false};
    SPGresult *retained[2]{nullptr, nullptr};
    auto worker = [&](int id, SPGconn *c) {
        bool valid = true;
        for (int loop = 0; loop < 2; ++loop) {
            valid = valid && SPQsendQuery(c, "SELECT generate_series(1,3)") == 1;
            valid = valid && (id == 0 ? SPQsetSingleRowMode(c) : SPQsetChunkedRowsMode(c, 2)) == 1;
            int next = 1;
            const int count = id == 0 ? 3 : 2;
            for (int chunk = 0; chunk < count; ++chunk) {
                spqtest::Result r(SPQgetResult(c));
                const int rows = id == 0 || chunk == 1 ? 1 : 2;
                bool shaped = r.r && SPQresultStatus(r) == (id == 0 ? SPGRES_SINGLE_TUPLE : SPGRES_TUPLES_CHUNK)
                    && SPQntuples(r) == rows && SPQnfields(r) == 1;
                valid = valid && shaped;
                if (shaped) for (int row = 0; row < rows; ++row, ++next) {
                    const char expected[]{static_cast<char>('0' + next), 0};
                    const char *s = SPQgetvalue(r, row, 0);
                    valid = valid && s && SPQgetisnull(r, row, 0) == 0 && std::strcmp(s, expected) == 0;
                }
                if (loop == 1 && chunk == 0) { retained[id] = r.r; r.r = nullptr; }
            }
            spqtest::Result end(SPQgetResult(c));
            valid = valid && end.r && SPQresultStatus(end) == SPGRES_TUPLES_OK
                && SPQntuples(end) == 0 && SPQnfields(end) == 1 && next == 4;
            spqtest::Result null(SPQgetResult(c)), again(SPQgetResult(c));
            valid = valid && !null.r && !again.r;
        }
        ok[id] = valid;
    };
    std::thread t1(worker, 0, a.c), t2(worker, 1, b.c);
    t1.join(); t2.join();
    spqtest::Result first(retained[0]), second(retained[1]);
    CHECK(ok[0]); CHECK(ok[1]);
    shape(first, SPGRES_SINGLE_TUPLE, 1); value(first, 0, "1");
    shape(second, SPGRES_TUPLES_CHUNK, 2); value(second, 0, "1"); value(second, 1, "2");
    reuse(a); reuse(b);
}
