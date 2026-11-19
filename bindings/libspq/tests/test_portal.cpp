#include <cerrno>
#include <climits>
#include <cstdio>
#include <cstring>
#include <functional>
#include <future>
#include <thread>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"

namespace {
void shape(SPGresult *r, SPQExecStatusType status, int rows, int fields) {
    REQUIRE(r != nullptr);
    REQUIRE(SPQresultStatus(r) == status);
    REQUIRE(SPQntuples(r) == rows);
    REQUIRE(SPQnfields(r) == fields);
}
void done(SPGconn *c) {
    spqtest::Result extra(SPQgetResult(c));
    REQUIRE(extra.r == nullptr);
}
void command(SPGresult *r) {
    shape(r, SPGRES_COMMAND_OK, 0, 0);
    CHECK(SPQXresultSuspended(r) == 0);
}
void sql(SPGconn *c, const char *text) {
    spqtest::Result r(SPQexec(c, text)); command(r); done(c);
}
void prepare(SPGconn *c, const char *text, int n = 0) {
    spqtest::Result r(SPQprepare(c, "s", text, n, nullptr)); command(r); done(c);
}
void bind(SPGconn *c, const char *portal = "p") {
    spqtest::Result r(SPQXbindPortal(c, portal, "s", 0, nullptr, nullptr, nullptr, 0));
    command(r); done(c);
}
void metadata(SPGresult *r, int col, const char *name, int format) {
    REQUIRE(SPQfname(r, col) != nullptr);
    CHECK(std::strcmp(SPQfname(r, col), name) == 0);
    CHECK(SPQftype(r, col) == 23);
    CHECK(SPQfsize(r, col) == 4);
    CHECK(SPQfmod(r, col) == -1);
    CHECK(SPQftable(r, col) == 0);
    CHECK(SPQftablecol(r, col) == 0);
    CHECK(SPQfformat(r, col) == format);
}
void series(SPGresult *r, int first, int rows, bool suspended, const char *tag) {
    shape(r, SPGRES_TUPLES_OK, rows, 1);
    metadata(r, 0, "generate_series", 0);
    CHECK(SPQbinaryTuples(r) == 0);
    CHECK(SPQXresultSuspended(r) == static_cast<int>(suspended));
    CHECK(std::strcmp(SPQcmdStatus(r), tag) == 0);
    for (int i = 0; i < rows; ++i) {
        char expected[16]; std::snprintf(expected, sizeof expected, "%d", first + i);
        CHECK(SPQgetisnull(r, i, 0) == 0);
        REQUIRE(SPQgetvalue(r, i, 0) != nullptr);
        CHECK(std::strcmp(SPQgetvalue(r, i, 0), expected) == 0);
        CHECK(SPQgetlength(r, i, 0) == static_cast<int>(std::strlen(expected)));
    }
}
void fatal(SPGresult *r, const char *state, const char *primary) {
    shape(r, SPGRES_FATAL_ERROR, 0, 0);
    REQUIRE(SPQresultErrorField(r, SPG_DIAG_SQLSTATE) != nullptr);
    REQUIRE(SPQresultErrorField(r, SPG_DIAG_MESSAGE_PRIMARY) != nullptr);
    CHECK(std::strcmp(SPQresultErrorField(r, SPG_DIAG_SQLSTATE), state) == 0);
    CHECK(std::strcmp(SPQresultErrorField(r, SPG_DIAG_MESSAGE_PRIMARY), primary) == 0);
    CHECK(SPQXresultSuspended(r) == 0);
}
void recovery(SPGconn *c) {
    spqtest::Result r(SPQexec(c, "SELECT 9"));
    shape(r, SPGRES_TUPLES_OK, 1, 1);
    CHECK(std::strcmp(SPQgetvalue(r, 0, 0), "9") == 0);
    CHECK(SPQXresultSuspended(r) == 0); done(c);
}
void client_error(SPGconn *c, const char *message) {
    REQUIRE(SPQerrorMessage(c) != nullptr);
    CHECK(std::strcmp(SPQerrorMessage(c), message) == 0); done(c);
}
// Used after fork: only C pre-Go guards, never doctest or destructors.
int rejected(SPGconn *c) {
    if (SPQXsendBindPortal(c, nullptr, nullptr, -1, nullptr, nullptr, nullptr, 0)) return 1;
    if (SPQXsendExecutePortal(c, nullptr, -1)) return 2;
    if (SPQXbindPortal(c, nullptr, nullptr, -1, nullptr, nullptr, nullptr, 0)) return 3;
    if (SPQXexecutePortal(c, nullptr, -1)) return 4;
    return 0;
}
}

TEST_CASE("portal: slices") {
    spqtest::Cluster cluster("portal-slices"); spqtest::Conn c(cluster);
    sql(c, "BEGIN"); prepare(c, "SELECT generate_series(1,5)");
    REQUIRE(SPQXsendBindPortal(c, "p", "s", 0, nullptr, nullptr, nullptr, 0) == 1);
    { spqtest::Result r(SPQgetResult(c)); command(r); } done(c);
    REQUIRE(SPQXsendExecutePortal(c, "p", 2) == 1);
    spqtest::Result held(SPQgetResult(c)); series(held, 1, 2, true, ""); done(c);
    const char *value = SPQgetvalue(held, 0, 0), *name = SPQfname(held, 0);
    REQUIRE(SPQXsendExecutePortal(c, "p", 2) == 1);
    { spqtest::Result r(SPQgetResult(c)); series(r, 3, 2, true, ""); } done(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 2)); series(r, 5, 1, false, "SELECT 1"); } done(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 2)); series(r, 0, 0, false, "SELECT 0"); } done(c);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_INTRANS);
    { spqtest::Result r(SPQclosePortal(c, "p")); command(r); } done(c);
    bind(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 0)); series(r, 1, 5, false, "SELECT 5"); } done(c);
    sql(c, "COMMIT"); recovery(c);
    SPQfinish(c.c); c.c = nullptr;
    series(held, 1, 2, true, "");
    CHECK(SPQgetvalue(held, 0, 0) == value); CHECK(std::strcmp(value, "1") == 0);
    CHECK(SPQfname(held, 0) == name); CHECK(std::strcmp(name, "generate_series") == 0);
}

TEST_CASE("portal: exact limit and unlimited") {
    spqtest::Cluster cluster("portal-exact"); spqtest::Conn c(cluster);
    sql(c, "BEGIN"); prepare(c, "SELECT generate_series(1,3)"); bind(c);
    for (int i = 1; i <= 3; ++i) {
        spqtest::Result r(SPQXexecutePortal(c, "p", 1)); series(r, i, 1, true, ""); done(c);
    }
    { spqtest::Result r(SPQXexecutePortal(c, "p", 1)); series(r, 0, 0, false, "SELECT 0"); } done(c);
    bind(c, "all");
    { spqtest::Result r(SPQXexecutePortal(c, "all", 0)); series(r, 1, 3, false, "SELECT 3"); } done(c);
    bind(c, "max");
    { spqtest::Result r(SPQXexecutePortal(c, "max", INT_MAX)); series(r, 1, 3, false, "SELECT 3"); } done(c);
    sql(c, "ROLLBACK"); recovery(c);
}

TEST_CASE("portal: unknown portal") {
    spqtest::Cluster cluster("portal-unknown"); spqtest::Conn c(cluster);
    REQUIRE(SPQXsendExecutePortal(c, "p", 2) == 1);
    { spqtest::Result r(SPQgetResult(c)); fatal(r, "34000", "portal \"p\" does not exist"); } done(c);
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE); recovery(c);
}

TEST_CASE("portal: outside a transaction") {
    spqtest::Cluster cluster("portal-outside"); spqtest::Conn c(cluster);
    prepare(c, "SELECT generate_series(1,3)"); bind(c);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 2)); fatal(r, "34000", "portal \"p\" does not exist"); } done(c);
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE); recovery(c);
}

TEST_CASE("portal: null arguments") {
    spqtest::Cluster cluster("portal-checks"); spqtest::Conn c(cluster);
    CHECK(SPQXresultSuspended(nullptr) == 0); CHECK(rejected(nullptr) == 0);
    auto bad_bind = [&](const char *p, const char *s, int n, const char *const *v,
                        const int *f, const char *message) {
        CHECK(SPQXsendBindPortal(c, p, s, n, v, nullptr, f, 0) == 0); client_error(c, message);
        spqtest::Result r(SPQXbindPortal(c, p, s, n, v, nullptr, f, 0));
        CHECK(r.r == nullptr); client_error(c, message);
    };
    bad_bind(nullptr, nullptr, -1, nullptr, nullptr, "portal name is a null pointer\n");
    bad_bind("p", nullptr, -1, nullptr, nullptr, "statement name is a null pointer\n");
    for (int n : {-1, 65536})
        bad_bind("p", "s", n, nullptr, nullptr, "number of parameters must be between 0 and 65535\n");
    const char bytes[]{0, 0, 0, 42}; const char *values[]{bytes}; int formats[]{1};
    bad_bind("p", "s", 1, values, formats, "length must be given for binary parameter\n");
    for (int variant = 0; variant < 2; ++variant) {
        const char *p = variant ? "p" : nullptr;
        const char *message = variant ? "number of rows must not be negative\n" : "portal name is a null pointer\n";
        CHECK(SPQXsendExecutePortal(c, p, -1) == 0); client_error(c, message);
        spqtest::Result r(SPQXexecutePortal(c, p, -1));
        CHECK(r.r == nullptr); client_error(c, message);
    }
    REQUIRE(SPQsendQuery(c, "SELECT 9") == 1);
    CHECK(SPQXsendBindPortal(c, nullptr, nullptr, -1, nullptr, nullptr, nullptr, 0) == 0);
    CHECK(std::strcmp(SPQerrorMessage(c), "another command is already in progress\n") == 0);
    CHECK(SPQXsendExecutePortal(c, nullptr, -1) == 0);
    CHECK(std::strcmp(SPQerrorMessage(c),
        "another command is already in progress\nanother command is already in progress\n") == 0);
    { spqtest::Result r(SPQgetResult(c)); shape(r, SPGRES_TUPLES_OK, 1, 1);
      CHECK(std::strcmp(SPQgetvalue(r, 0, 0), "9") == 0); } done(c);
    sql(c, "BEGIN");
    { spqtest::Result r(SPQprepare(c, "", "SELECT 9", 0, nullptr)); command(r); }
    { spqtest::Result r(SPQXbindPortal(c, "", "", 0, nullptr, nullptr, nullptr, 0)); command(r); } done(c);
    { spqtest::Result r(SPQXexecutePortal(c, "", 0)); shape(r, SPGRES_TUPLES_OK, 1, 1);
      CHECK(std::strcmp(SPQgetvalue(r, 0, 0), "9") == 0); } done(c);
    sql(c, "ROLLBACK"); recovery(c);
}

TEST_CASE("portal: parameters binary null and ownership") {
    spqtest::Cluster cluster("portal-binary"); spqtest::Conn c(cluster);
    sql(c, "BEGIN"); prepare(c, "SELECT $1::int4 AS n, $2::int4 AS z", 2);
    {
        char p[]{'p', 0}, s[]{'s', 0}, bytes[]{0, 0, 0, 42};
        const char *values[]{bytes, nullptr}; int lengths[]{4, 0}, formats[]{1, 1};
        REQUIRE(SPQXsendBindPortal(c, p, s, 2, values, lengths, formats, 1) == 1);
        p[0] = 'x'; s[0] = 'x'; bytes[3] = 99;
        values[0] = nullptr; lengths[0] = 0; formats[0] = 0;
    }
    { spqtest::Result r(SPQgetResult(c)); command(r); } done(c);
    { char p[]{'p', 0}; REQUIRE(SPQXsendExecutePortal(c, p, 1) == 1); p[0] = 'x'; }
    spqtest::Result held(SPQgetResult(c)); shape(held, SPGRES_TUPLES_OK, 1, 2); done(c);
    CHECK(SPQXresultSuspended(held) == 1); CHECK(std::strcmp(SPQcmdStatus(held), "") == 0);
    for (int i = 0; i < 2; ++i) metadata(held, i, i ? "z" : "n", 1);
    CHECK(SPQbinaryTuples(held) == 1); CHECK(SPQgetisnull(held, 0, 0) == 0);
    CHECK(SPQgetlength(held, 0, 0) == 4); CHECK(SPQgetisnull(held, 0, 1) == 1);
    CHECK(SPQgetlength(held, 0, 1) == 0);
    const char *value = SPQgetvalue(held, 0, 0), *null = SPQgetvalue(held, 0, 1), *name = SPQfname(held, 0);
    REQUIRE(value != nullptr); REQUIRE(null != nullptr);
    const char expected[]{0, 0, 0, 42, 0}; CHECK(std::memcmp(value, expected, sizeof expected) == 0);
    CHECK(null[0] == 0);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 0)); shape(r, SPGRES_TUPLES_OK, 0, 2);
      for (int i = 0; i < 2; ++i) metadata(r, i, i ? "z" : "n", 1);
      CHECK(SPQbinaryTuples(r) == 1); CHECK(SPQXresultSuspended(r) == 0);
      CHECK(std::strcmp(SPQcmdStatus(r), "SELECT 0") == 0); } done(c);
    { spqtest::Result r(SPQclosePortal(c, "p")); command(r); } done(c);
    const char *new_values[]{"7", nullptr};
    { spqtest::Result r(SPQXbindPortal(c, "p", "s", 2, new_values, nullptr, nullptr, 0)); command(r); } done(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 0)); shape(r, SPGRES_TUPLES_OK, 1, 2);
      CHECK(std::strcmp(SPQgetvalue(r, 0, 0), "7") == 0); CHECK(SPQXresultSuspended(r) == 0); } done(c);
    sql(c, "COMMIT"); recovery(c); SPQfinish(c.c); c.c = nullptr;
    CHECK(SPQXresultSuspended(held) == 1); CHECK(SPQgetvalue(held, 0, 0) == value);
    CHECK(SPQgetvalue(held, 0, 1) == null); CHECK(null[0] == 0);
    CHECK(std::memcmp(value, expected, sizeof expected) == 0);
    CHECK(SPQfname(held, 0) == name); CHECK(std::strcmp(name, "n") == 0);
    metadata(held, 0, "n", 1); metadata(held, 1, "z", 1);
}

TEST_CASE("portal: no rows and empty query") {
    spqtest::Cluster cluster("portal-no-rows"); spqtest::Conn c(cluster);
    sql(c, "CREATE TABLE t (n int4)"); sql(c, "BEGIN"); prepare(c, "INSERT INTO t VALUES (7)"); bind(c);
    { spqtest::Result r(SPQexec(c, "SELECT count(*) FROM t")); shape(r, SPGRES_TUPLES_OK, 1, 1);
      CHECK(std::strcmp(SPQgetvalue(r, 0, 0), "0") == 0); } done(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 1)); command(r);
      CHECK(std::strcmp(SPQcmdStatus(r), "INSERT 0 1") == 0); } done(c);
    { spqtest::Result r(SPQexec(c, "SELECT count(*) FROM t")); shape(r, SPGRES_TUPLES_OK, 1, 1);
      CHECK(std::strcmp(SPQgetvalue(r, 0, 0), "1") == 0); } done(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 1)); REQUIRE(r.r != nullptr);
      CHECK(SPQresultStatus(r) == SPGRES_FATAL_ERROR);
      CHECK(std::strcmp(SPQresultErrorField(r, SPG_DIAG_SQLSTATE), "55000") == 0);
      CHECK(SPQXresultSuspended(r) == 0); } done(c);
    sql(c, "ROLLBACK"); sql(c, "BEGIN");
    { spqtest::Result r(SPQprepare(c, "empty", "", 0, nullptr)); command(r); } done(c);
    { spqtest::Result r(SPQXbindPortal(c, "empty", "empty", 0, nullptr, nullptr, nullptr, 0)); command(r); } done(c);
    { spqtest::Result r(SPQXexecutePortal(c, "empty", 1)); shape(r, SPGRES_EMPTY_QUERY, 0, 0);
      CHECK(SPQXresultSuspended(r) == 0); } done(c);
    sql(c, "ROLLBACK"); recovery(c);
}

TEST_CASE("portal: execution error and rollback") {
    spqtest::Cluster cluster("portal-error"); spqtest::Conn c(cluster);
    sql(c, "BEGIN"); prepare(c, "SELECT 1 / (2 - generate_series(1,3))"); bind(c);
    REQUIRE(SPQXsendExecutePortal(c, "p", 2) == 1);
    { spqtest::Result r(SPQgetResult(c)); fatal(r, "22012", "division by zero"); } done(c);
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK); CHECK(SPQtransactionStatus(c) == SPQTRANS_INERROR);
    sql(c, "ROLLBACK"); CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE); recovery(c);
}

TEST_CASE("portal: duplicate identity and close reuse") {
    spqtest::Cluster cluster("portal-identity"); spqtest::Conn c(cluster);
    sql(c, "BEGIN"); prepare(c, "SELECT generate_series(1,3)"); bind(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 1)); series(r, 1, 1, true, ""); } done(c);
    { spqtest::Result r(SPQclosePrepared(c, "s")); command(r); } done(c);
    prepare(c, "SELECT generate_series(11,13)");
    { spqtest::Result r(SPQXexecutePortal(c, "p", 1)); series(r, 2, 1, true, ""); } done(c);
    { spqtest::Result r(SPQclosePortal(c, "p")); command(r); } done(c); bind(c);
    { spqtest::Result r(SPQXexecutePortal(c, "p", 1)); series(r, 11, 1, true, ""); } done(c);
    { spqtest::Result r(SPQXbindPortal(c, "p", "s", 0, nullptr, nullptr, nullptr, 0));
      fatal(r, "42P03", "cursor \"p\" already exists"); } done(c);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_INERROR);
    sql(c, "ROLLBACK"); CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE); recovery(c);
}

TEST_CASE("portal: fork guards") {
    spqtest::Cluster cluster("portal-fork"); spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const pid_t child = fork();
    if (child == 0) { alarm(10); _exit(rejected(c.c)); }
    REQUIRE(child >= 0);
    int status = 0; pid_t waited;
    do { waited = waitpid(child, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == child); REQUIRE(WIFEXITED(status)); CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK); recovery(c);
}

TEST_CASE("portal: independent connection threads") {
    spqtest::Cluster cluster("portal-threads"); spqtest::Conn a(cluster), b(cluster);
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK); REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    sql(a, "BEGIN"); prepare(a, "SELECT generate_series(1,3)"); bind(a);
    spqtest::Result held(SPQXexecutePortal(a, "p", 1)); series(held, 1, 1, true, ""); done(a);
    sql(b, "BEGIN"); prepare(b, "SELECT generate_series(11,13)"); bind(b);
    const char *saved = SPQgetvalue(held, 0, 0);
    bool ok[2]{false, false}; std::promise<void> start; auto gate = start.get_future().share();
    auto worker = [&](SPGconn *c, int first, int count, bool &success) noexcept {
        try {
            gate.wait();
            for (int i = 0; i < count; ++i) {
                spqtest::Result r(SPQXexecutePortal(c, "p", 1));
                char expected[16]; std::snprintf(expected, sizeof expected, "%d", first + i);
                if (!r.r || SPQresultStatus(r) != SPGRES_TUPLES_OK || SPQntuples(r) != 1 ||
                    SPQnfields(r) != 1 || !SPQXresultSuspended(r) ||
                    std::strcmp(SPQcmdStatus(r), "") || !SPQgetvalue(r, 0, 0) ||
                    std::strcmp(SPQgetvalue(r, 0, 0), expected)) return;
                spqtest::Result extra(SPQgetResult(c)); if (extra.r) return;
                if (SPQgetvalue(held, 0, 0) != saved || std::strcmp(saved, "1") ||
                    !SPQXresultSuspended(held)) return;
            }
            spqtest::Result end(SPQXexecutePortal(c, "p", 1));
            if (!end.r || SPQresultStatus(end) != SPGRES_TUPLES_OK || SPQntuples(end) != 0 ||
                SPQXresultSuspended(end) || std::strcmp(SPQcmdStatus(end), "SELECT 0")) return;
            spqtest::Result extra(SPQgetResult(c)); if (extra.r) return;
            success = true;
        } catch (...) { success = false; }
    };
    std::thread x(worker, a.c, 2, 2, std::ref(ok[0]));
    std::thread y(worker, b.c, 11, 3, std::ref(ok[1])); start.set_value(); x.join(); y.join();
    CHECK(ok[0]); CHECK(ok[1]); series(held, 1, 1, true, "");
    sql(a, "ROLLBACK"); sql(b, "ROLLBACK"); recovery(a); recovery(b);
}
