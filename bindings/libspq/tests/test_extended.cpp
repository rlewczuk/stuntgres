#include <cerrno>
#include <cstdio>
#include <cstring>
#include <functional>
#include <memory>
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
void scalar(SPGresult *r, const char *value) {
    shape(r, SPGRES_TUPLES_OK, 1, 1);
    REQUIRE(SPQgetisnull(r, 0, 0) == 0);
    REQUIRE(SPQgetvalue(r, 0, 0) != nullptr);
    CHECK(std::strcmp(SPQgetvalue(r, 0, 0), value) == 0);
    CHECK(SPQgetlength(r, 0, 0) == static_cast<int>(std::strlen(value)));
}
void command(SPGresult *r) { shape(r, SPGRES_COMMAND_OK, 0, 0); }
void done(SPGconn *c) {
    spqtest::Result extra(SPQgetResult(c));
    REQUIRE(extra.r == nullptr);
    spqtest::Result again(SPQgetResult(c));
    REQUIRE(again.r == nullptr);
}
void client_error(SPGconn *c, const char *message) {
    REQUIRE(SPQerrorMessage(c) != nullptr);
    CHECK(std::strcmp(SPQerrorMessage(c), message) == 0);
    done(c);
}
void fatal(SPGresult *r, const char *line) {
    shape(r, SPGRES_FATAL_ERROR, 0, 0);
    REQUIRE(SPQresultErrorMessage(r) != nullptr);
    // Check the exact stable formatted primary line, not optional context lines.
    CHECK(std::strncmp(SPQresultErrorMessage(r), line, std::strlen(line)) == 0);
}
void recovery(SPGconn *c) {
    spqtest::Result r(SPQexecParams(c, "SELECT 9", 0, nullptr, nullptr, nullptr, nullptr, 0));
    scalar(r, "9");
    done(c);
}
void description(SPGresult *r, const char *field) {
    shape(r, SPGRES_COMMAND_OK, 0, 1);
    REQUIRE(SPQfname(r, 0) != nullptr);
    CHECK(std::strcmp(SPQfname(r, 0), field) == 0);
    CHECK(SPQftype(r, 0) == 23);
}
// This also runs in a fork child: C guards only, no assertions or Go entry.
int rejected_connection(SPGconn *c) {
    if (SPQsendQueryParams(c, "SELECT 1", 0, nullptr, nullptr, nullptr, nullptr, 0)) return 1;
    if (SPQsendPrepare(c, "s", "SELECT 1", 0, nullptr)) return 2;
    if (SPQsendQueryPrepared(c, "s", 0, nullptr, nullptr, nullptr, 0)) return 3;
    if (SPQsendDescribePrepared(c, "s")) return 4;
    if (SPQsendDescribePortal(c, "p")) return 5;
    if (SPQsendClosePrepared(c, "s")) return 6;
    if (SPQsendClosePortal(c, "p")) return 7;
    if (SPQexecParams(c, "SELECT 1", 0, nullptr, nullptr, nullptr, nullptr, 0)) return 8;
    if (SPQprepare(c, "s", "SELECT 1", 0, nullptr)) return 9;
    if (SPQexecPrepared(c, "s", 0, nullptr, nullptr, nullptr, 0)) return 10;
    if (SPQdescribePrepared(c, "s")) return 11;
    if (SPQdescribePortal(c, "p")) return 12;
    if (SPQclosePrepared(c, "s")) return 13;
    if (SPQclosePortal(c, "p")) return 14;
    return 0;
}
}

TEST_CASE("extended: text parameters") {
    spqtest::Cluster cluster("extended-text");
    spqtest::Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const char *values[]{"O'Reilly", "41"};
    int lengths[]{1, 0};
    spqtest::Result r(SPQexecParams(c, "SELECT $1::text, $2::int4", 2, nullptr, values, lengths, nullptr, 0));
    shape(r, SPGRES_TUPLES_OK, 1, 2);
    for (int i = 0; i < 2; ++i) {
        CHECK(SPQgetisnull(r, 0, i) == 0);
        CHECK(std::strcmp(SPQgetvalue(r, 0, i), values[i]) == 0);
        CHECK(SPQfformat(r, i) == 0);
    }
    CHECK(SPQftype(r, 0) == 25);
    CHECK(SPQftype(r, 1) == 23);
    const char binary[]{0, 0, 0, 41};
    values[1] = binary;
    lengths[1] = 4;
    int formats[]{0, 1};
    spqtest::Result mixed(SPQexecParams(c, "SELECT $1::text, $2::int4", 2, nullptr, values, lengths, formats, 0));
    shape(mixed, SPGRES_TUPLES_OK, 1, 2);
    CHECK(std::strcmp(SPQgetvalue(mixed, 0, 0), "O'Reilly") == 0);
    CHECK(std::strcmp(SPQgetvalue(mixed, 0, 1), "41") == 0);
    CHECK(SPQfformat(mixed, 0) == 0);
    CHECK(SPQfformat(mixed, 1) == 0);
}

TEST_CASE("extended: binary parameter and result") {
    spqtest::Cluster cluster("extended-binary");
    spqtest::Conn c(cluster);
    const char input[]{0, 0, 0, 41}, expected[]{0, 0, 0, 42};
    const char *values[]{input};
    SPQOid types[]{23};
    int lengths[]{4}, formats[]{1};
    spqtest::Result r(SPQexecParams(c, "SELECT $1::int4 + 1", 1, types, values, lengths, formats, 1));
    shape(r, SPGRES_TUPLES_OK, 1, 1);
    CHECK(SPQgetisnull(r, 0, 0) == 0);
    CHECK(SPQgetlength(r, 0, 0) == 4);
    CHECK(SPQfformat(r, 0) == 1);
    CHECK(SPQbinaryTuples(r) == 1);
    CHECK(std::memcmp(SPQgetvalue(r, 0, 0), expected, sizeof expected) == 0);
    const char bytes[]{'a', 0, 'b'};
    values[0] = bytes;
    lengths[0] = sizeof bytes;
    types[0] = 17;
    spqtest::Result embedded(SPQexecParams(c, "SELECT $1::bytea", 1, types, values, lengths, formats, 1));
    shape(embedded, SPGRES_TUPLES_OK, 1, 1);
    CHECK(SPQgetisnull(embedded, 0, 0) == 0);
    CHECK(SPQgetlength(embedded, 0, 0) == 3);
    CHECK(std::memcmp(SPQgetvalue(embedded, 0, 0), bytes, sizeof bytes) == 0);
    lengths[0] = 0;
    spqtest::Result empty(SPQexecParams(c, "SELECT $1::text", 1, nullptr, values, lengths, formats, 0));
    scalar(empty, "");
}

TEST_CASE("extended: null parameter") {
    spqtest::Cluster cluster("extended-null");
    spqtest::Conn c(cluster);
    const char *values[]{nullptr};
    int binary[]{1};
    for (int variant = 0; variant < 3; ++variant) {
        spqtest::Result r(SPQexecParams(c, "SELECT $1::text", 1, nullptr,
            variant == 1 ? nullptr : values, nullptr, variant == 2 ? binary : nullptr, 0));
        shape(r, SPGRES_TUPLES_OK, 1, 1);
        CHECK(SPQgetisnull(r, 0, 0) == 1);
        CHECK(SPQgetlength(r, 0, 0) == 0);
    }
    values[0] = "";
    spqtest::Result empty(SPQexecParams(c, "SELECT $1::text", 1, nullptr, values, nullptr, nullptr, 0));
    scalar(empty, "");
    CHECK(rejected_connection(nullptr) == 0);
    const pid_t child = fork();
    REQUIRE(child >= 0);
    if (child == 0) { alarm(10); _exit(rejected_connection(c.c)); }
    int status = 0;
    pid_t waited;
    do { waited = waitpid(child, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == child);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    recovery(c);
}

TEST_CASE("extended: parameter types") {
    spqtest::Cluster cluster("extended-types");
    spqtest::Conn c(cluster);
    const char *values[]{"41"};
    SPQOid explicit_type[]{23}, inferred[]{0};
    for (int variant = 0; variant < 3; ++variant) {
        spqtest::Result r(SPQexecParams(c, variant == 0 ? "SELECT $1" : "SELECT $1::int4", 1,
            variant == 0 ? explicit_type : variant == 1 ? nullptr : inferred, values, nullptr, nullptr, 0));
        scalar(r, "41");
        CHECK(SPQftype(r, 0) == 23);
    }
    spqtest::Result zero(SPQexecParams(c, "SELECT 42", 0, nullptr, nullptr, nullptr, nullptr, 0));
    scalar(zero, "42");
}

TEST_CASE("extended: missing binary length") {
    spqtest::Cluster cluster("extended-missing-length");
    spqtest::Conn c(cluster);
    spqtest::Result prep(SPQprepare(c, "s", "SELECT $1::int4", 1, nullptr));
    command(prep);
    const char bytes[]{0, 0, 0, 41};
    const char *values[]{bytes};
    int formats[]{1};
    const char *error = "length must be given for binary parameter\n";
    CHECK(SPQsendQueryParams(c, "SELECT $1::int4", 1, nullptr, values, nullptr, formats, 0) == 0);
    client_error(c, error);
    spqtest::Result a(SPQexecParams(c, "SELECT $1::int4", 1, nullptr, values, nullptr, formats, 0));
    CHECK(a.r == nullptr);
    client_error(c, error);
    CHECK(SPQsendQueryPrepared(c, "s", 1, values, nullptr, formats, 0) == 0);
    client_error(c, error);
    spqtest::Result b(SPQexecPrepared(c, "s", 1, values, nullptr, formats, 0));
    CHECK(b.r == nullptr);
    client_error(c, error);
    recovery(c);
}

TEST_CASE("extended: parameter count") {
    spqtest::Cluster cluster("extended-count");
    spqtest::Conn c(cluster);
    const char *error = "number of parameters must be between 0 and 65535\n";
    for (int n : {-1, 65536}) {
        CHECK(SPQsendQueryParams(c, "SELECT 42", n, nullptr, nullptr, nullptr, nullptr, 0) == 0);
        client_error(c, error);
        spqtest::Result a(SPQexecParams(c, "SELECT 42", n, nullptr, nullptr, nullptr, nullptr, 0));
        CHECK(a.r == nullptr); client_error(c, error);
        CHECK(SPQsendPrepare(c, "s", "SELECT 42", n, nullptr) == 0);
        client_error(c, error);
        spqtest::Result b(SPQprepare(c, "s", "SELECT 42", n, nullptr));
        CHECK(b.r == nullptr); client_error(c, error);
        CHECK(SPQsendQueryPrepared(c, "s", n, nullptr, nullptr, nullptr, 0) == 0);
        client_error(c, error);
        spqtest::Result d(SPQexecPrepared(c, "s", n, nullptr, nullptr, nullptr, 0));
        CHECK(d.r == nullptr); client_error(c, error);
    }
    spqtest::Result prep(SPQprepare(c, "zero", "SELECT 42", 0, nullptr)); command(prep);
    spqtest::Result zero(SPQexecPrepared(c, "zero", 0, nullptr, nullptr, nullptr, 0)); scalar(zero, "42");
    // Nil validation precedes parameter-count validation.
    CHECK(SPQsendQueryParams(c, nullptr, -1, nullptr, nullptr, nullptr, nullptr, 0) == 0);
    client_error(c, "command string is a null pointer\n");
    spqtest::Result nq(SPQexecParams(c, nullptr, -1, nullptr, nullptr, nullptr, nullptr, 0));
    CHECK(nq.r == nullptr); client_error(c, "command string is a null pointer\n");
    CHECK(SPQsendPrepare(c, nullptr, nullptr, -1, nullptr) == 0);
    client_error(c, "statement name is a null pointer\n");
    spqtest::Result nn(SPQprepare(c, nullptr, nullptr, -1, nullptr));
    CHECK(nn.r == nullptr); client_error(c, "statement name is a null pointer\n");
    CHECK(SPQsendPrepare(c, "s", nullptr, -1, nullptr) == 0);
    client_error(c, "command string is a null pointer\n");
    spqtest::Result np(SPQprepare(c, "s", nullptr, -1, nullptr));
    CHECK(np.r == nullptr); client_error(c, "command string is a null pointer\n");
    CHECK(SPQsendQueryPrepared(c, nullptr, -1, nullptr, nullptr, nullptr, 0) == 0);
    client_error(c, "statement name is a null pointer\n");
    spqtest::Result ne(SPQexecPrepared(c, nullptr, -1, nullptr, nullptr, nullptr, 0));
    CHECK(ne.r == nullptr); client_error(c, "statement name is a null pointer\n");
    recovery(c);
}

TEST_CASE("extended: prepare and execute twice") {
    spqtest::Cluster cluster("extended-lifetime");
    spqtest::Conn c(cluster);
    spqtest::Result prep(SPQprepare(c, "s1", "SELECT $1::int4 + 1", 1, nullptr)); command(prep);
    const char *values[]{"41"};
    spqtest::Result first(SPQexecPrepared(c, "s1", 1, values, nullptr, nullptr, 0)); scalar(first, "42");
    const char *retained = SPQgetvalue(first, 0, 0);
    values[0] = "6";
    spqtest::Result second(SPQexecPrepared(c, "s1", 1, values, nullptr, nullptr, 0)); scalar(second, "7");
    scalar(first, "42");
    CHECK(SPQgetvalue(first, 0, 0) == retained);
    SPQfinish(c.c); c.c = nullptr;
    scalar(first, "42");
    CHECK(SPQgetvalue(first, 0, 0) == retained);
    CHECK(std::strcmp(retained, "42") == 0);
}

TEST_CASE("extended: describe prepared") {
    spqtest::Cluster cluster("extended-describe-statement");
    spqtest::Conn c(cluster);
    spqtest::Result prep(SPQprepare(c, "s", "SELECT $1::int4 AS answer", 1, nullptr)); command(prep);
    spqtest::Result r(SPQdescribePrepared(c, "s")); description(r, "answer");
    CHECK(SPQnparams(r) == 1);
    CHECK(SPQparamtype(r, 0) == 23);
    CHECK(SPQparamtype(r, -1) == SPQInvalidOid);
    CHECK(SPQparamtype(r, 1) == SPQInvalidOid);
    spqtest::Result table(SPQexec(c, "CREATE TABLE t (id int4)")); command(table);
    spqtest::Result insert(SPQprepare(c, "ins", "INSERT INTO t VALUES ($1::int4)", 1, nullptr)); command(insert);
    spqtest::Result d(SPQdescribePrepared(c, "ins")); command(d);
    CHECK(SPQnparams(d) == 1);
    CHECK(SPQparamtype(d, 0) == 23);
    spqtest::Result unnamed(SPQprepare(c, "", "SELECT 42 AS answer", 0, nullptr)); command(unnamed);
    spqtest::Result ud(SPQdescribePrepared(c, nullptr)); description(ud, "answer");
    spqtest::Result uc(SPQclosePrepared(c, nullptr)); command(uc);
    REQUIRE(SPQsendPrepare(c, "", "SELECT 42 AS answer", 0, nullptr) == 1);
    { spqtest::Result p(SPQgetResult(c)); command(p); } done(c);
    REQUIRE(SPQsendDescribePrepared(c, nullptr) == 1);
    { spqtest::Result p(SPQgetResult(c)); description(p, "answer"); } done(c);
    REQUIRE(SPQsendClosePrepared(c, nullptr) == 1);
    { spqtest::Result p(SPQgetResult(c)); command(p); } done(c);
}

TEST_CASE("extended: describe portal") {
    spqtest::Cluster cluster("extended-describe-portal");
    spqtest::Conn c(cluster);
    spqtest::Result begin(SPQexec(c, "BEGIN")); command(begin);
    spqtest::Result declare(SPQexec(c, "DECLARE c1 CURSOR FOR SELECT 1 AS a")); command(declare);
    spqtest::Result r(SPQdescribePortal(c, "c1")); description(r, "a");
    CHECK(SPQtransactionStatus(c) == SPQTRANS_INTRANS);
    spqtest::Result fetch(SPQexec(c, "FETCH NEXT FROM c1")); scalar(fetch, "1");
    spqtest::Result close(SPQclosePortal(c, "c1")); command(close);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_INTRANS);
    spqtest::Result rollback(SPQexec(c, "ROLLBACK")); command(rollback);
    // NULL portal names mean the unnamed portal, not a nil-name client error.
    spqtest::Result absent(SPQdescribePortal(c, nullptr));
    fatal(absent, "ERROR:  portal \"\" does not exist\n");
    spqtest::Result missing(SPQclosePortal(c, nullptr)); command(missing);
    REQUIRE(SPQsendDescribePortal(c, nullptr) == 1);
    { spqtest::Result p(SPQgetResult(c)); fatal(p, "ERROR:  portal \"\" does not exist\n"); } done(c);
    REQUIRE(SPQsendClosePortal(c, nullptr) == 1);
    { spqtest::Result p(SPQgetResult(c)); command(p); } done(c);
}

TEST_CASE("extended: close prepared") {
    spqtest::Cluster cluster("extended-close");
    spqtest::Conn c(cluster);
    spqtest::Result prep(SPQprepare(c, "s1", "SELECT 42", 0, nullptr)); command(prep);
    spqtest::Result close(SPQclosePrepared(c, "s1")); command(close);
    spqtest::Result bad(SPQexecPrepared(c, "s1", 0, nullptr, nullptr, nullptr, 0));
    fatal(bad, "ERROR:  prepared statement \"s1\" does not exist\n");
    spqtest::Result missing(SPQclosePrepared(c, "s1")); command(missing);
    spqtest::Result reuse(SPQprepare(c, "s1", "SELECT 42", 0, nullptr)); command(reuse);
}

TEST_CASE("extended: several statements rejected") {
    spqtest::Cluster cluster("extended-multiple");
    spqtest::Conn c(cluster);
    spqtest::Result q(SPQexecParams(c, "SELECT 1; SELECT 2", 0, nullptr, nullptr, nullptr, nullptr, 0));
    fatal(q, "ERROR:  cannot insert multiple commands into a prepared statement\n"); done(c);
    spqtest::Result p(SPQprepare(c, "bad", "SELECT 1; SELECT 2", 0, nullptr));
    fatal(p, "ERROR:  cannot insert multiple commands into a prepared statement\n"); done(c);
    spqtest::Result one(SPQexecParams(c, "SELECT 1;", 0, nullptr, nullptr, nullptr, nullptr, 0)); scalar(one, "1");
    spqtest::Result prep(SPQprepare(c, "one", "SELECT 1;", 0, nullptr)); command(prep);
}

TEST_CASE("extended: send forms") {
    spqtest::Cluster cluster("extended-send");
    spqtest::Conn c(cluster);
    // Destroy every borrowed input before collection, including parallel arrays.
    {
        auto query = std::make_unique<char[]>(32);
        auto value = std::make_unique<char[]>(3);
        auto values = std::make_unique<const char *[]>(1);
        auto types = std::make_unique<SPQOid[]>(1);
        auto lengths = std::make_unique<int[]>(1);
        auto formats = std::make_unique<int[]>(1);
        std::strcpy(query.get(), "SELECT $1::int4 + 1");
        std::strcpy(value.get(), "41"); values[0] = value.get();
        types[0] = 23; lengths[0] = 2; formats[0] = 0;
        REQUIRE(SPQsendQueryParams(c, query.get(), 1, types.get(), values.get(), lengths.get(), formats.get(), 0) == 1);
        std::memset(query.get(), 'x', 31); std::strcpy(value.get(), "99");
        types[0] = 25; lengths[0] = 0; formats[0] = 1; values[0] = nullptr;
    }
    { spqtest::Result r(SPQgetResult(c)); scalar(r, "42"); } done(c);
    {
        auto name = std::make_unique<char[]>(8);
        auto query = std::make_unique<char[]>(40);
        auto types = std::make_unique<SPQOid[]>(1);
        std::strcpy(name.get(), "owned"); std::strcpy(query.get(), "SELECT $1 AS answer"); types[0] = 23;
        REQUIRE(SPQsendPrepare(c, name.get(), query.get(), 1, types.get()) == 1);
        std::strcpy(name.get(), "other"); std::memset(query.get(), 'x', 39); types[0] = 25;
    }
    { spqtest::Result r(SPQgetResult(c)); command(r); } done(c);
    {
        auto name = std::make_unique<char[]>(8);
        auto value = std::make_unique<char[]>(4);
        auto values = std::make_unique<const char *[]>(1);
        auto lengths = std::make_unique<int[]>(1);
        auto formats = std::make_unique<int[]>(1);
        std::strcpy(name.get(), "owned");
        value[0] = 0; value[1] = 0; value[2] = 0; value[3] = 42;
        values[0] = value.get(); lengths[0] = 4; formats[0] = 1;
        REQUIRE(SPQsendQueryPrepared(c, name.get(), 1, values.get(), lengths.get(), formats.get(), 0) == 1);
        std::strcpy(name.get(), "other"); std::memset(value.get(), 0, 4);
        values[0] = nullptr; lengths[0] = 0; formats[0] = 0;
    }
    { spqtest::Result r(SPQgetResult(c)); scalar(r, "42"); } done(c);
    REQUIRE(SPQsendDescribePrepared(c, "owned") == 1);
    { spqtest::Result r(SPQgetResult(c)); description(r, "answer"); CHECK(SPQnparams(r) == 1); CHECK(SPQparamtype(r, 0) == 23); } done(c);
    REQUIRE(SPQsendClosePrepared(c, "owned") == 1);
    { spqtest::Result r(SPQgetResult(c)); command(r); } done(c);
    spqtest::Result begin(SPQexec(c, "BEGIN")); command(begin);
    spqtest::Result declare(SPQexec(c, "DECLARE c1 CURSOR FOR SELECT 1 AS a")); command(declare);
    REQUIRE(SPQsendDescribePortal(c, "c1") == 1);
    { spqtest::Result r(SPQgetResult(c)); description(r, "a"); } done(c);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_INTRANS);
    REQUIRE(SPQsendClosePortal(c, "c1") == 1);
    { spqtest::Result r(SPQgetResult(c)); command(r); } done(c);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_INTRANS);
    spqtest::Result rollback(SPQexec(c, "ROLLBACK")); command(rollback);
}

TEST_CASE("extended: error leaves the connection usable") {
    spqtest::Cluster cluster("extended-recovery");
    spqtest::Conn c(cluster);
    REQUIRE(SPQsendQueryParams(c, "SELECT nope", 0, nullptr, nullptr, nullptr, nullptr, 0) == 1);
    spqtest::Result bad(SPQgetResult(c)); fatal(bad, "ERROR:  column \"nope\" does not exist\n"); done(c);
    const char *message = SPQresultErrorMessage(bad);
    const std::string retained(message);
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK);
    recovery(c);
    CHECK(SPQresultErrorMessage(bad) == message);
    CHECK(std::strcmp(message, retained.c_str()) == 0);
    spqtest::Result begin(SPQexec(c, "BEGIN")); command(begin);
    REQUIRE(SPQsendQueryParams(c, "SELECT nope", 0, nullptr, nullptr, nullptr, nullptr, 0) == 1);
    { spqtest::Result r(SPQgetResult(c)); fatal(r, "ERROR:  column \"nope\" does not exist\n"); } done(c);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_INERROR);
    spqtest::Result rollback(SPQexec(c, "ROLLBACK")); command(rollback);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE);
    recovery(c);
    spqtest::Conn other(cluster);
    REQUIRE(SPQstatus(other) == SPQ_CONNECTION_OK);
    bool ok[2]{false, false};
    auto worker = [](SPGconn *conn, int base, bool &success) noexcept {
        try {
            spqtest::Result prep(SPQprepare(conn, "thread", "SELECT $1::int4", 1, nullptr));
            if (!prep.r || SPQresultStatus(prep) != SPGRES_COMMAND_OK) return;
            char original[16]; std::snprintf(original, sizeof original, "%d", base);
            const char *initial[]{original};
            spqtest::Result held(SPQexecPrepared(conn, "thread", 1,
                initial, nullptr, nullptr, 0));
            if (!held.r || SPQresultStatus(held) != SPGRES_TUPLES_OK ||
                SPQntuples(held) != 1 || SPQnfields(held) != 1 || SPQgetisnull(held, 0, 0) != 0) return;
            const char *saved = SPQgetvalue(held, 0, 0);
            if (!saved || std::strcmp(saved, original)) return;
            for (int i = 0; i < 16; ++i) {
                char text[16]; std::snprintf(text, sizeof text, "%d", base + i);
                const char *values[]{text};
                spqtest::Result a(SPQexecPrepared(conn, "thread", 1, values, nullptr, nullptr, 0));
                spqtest::Result b(SPQexecParams(conn, "SELECT $1::int4", 1, nullptr, values, nullptr, nullptr, 0));
                for (SPGresult *r : {a.r, b.r}) {
                    if (!r || SPQresultStatus(r) != SPGRES_TUPLES_OK || SPQntuples(r) != 1 ||
                        SPQnfields(r) != 1 || SPQgetisnull(r, 0, 0) || std::strcmp(SPQgetvalue(r, 0, 0), text)) return;
                }
                if (SPQgetvalue(held, 0, 0) != saved || std::strcmp(saved, original)) return;
            }
            success = true;
        } catch (...) { success = false; }
    };
    std::thread a(worker, c.c, 100, std::ref(ok[0]));
    std::thread b(worker, other.c, 200, std::ref(ok[1]));
    a.join(); b.join();
    CHECK(ok[0]); CHECK(ok[1]);
    // Sequential transfer back to the original caller, with no shared-connection overlap.
    recovery(c); recovery(other);
    CHECK(std::strcmp(message, retained.c_str()) == 0);
}
