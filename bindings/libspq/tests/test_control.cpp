#include "spqtest.h"

#include <algorithm>
#include <array>
#include <cerrno>
#include <cstring>
#include <string>
#include <thread>
#include <sys/wait.h>
#include <unistd.h>

namespace {
using spqtest::Cluster;
using spqtest::Conn;
using spqtest::Result;
const char *tx_error = "cannot reset or restore the database inside a transaction block\n";
const char *busy_error = "cannot reset, dump or restore the database while a command is in progress\n";
const char *child_error = "libspq cannot be used in a process forked after the library was loaded";

void command(SPGconn *c, const char *sql, const char *tag) {
    Result r(SPQexec(c, sql));
    REQUIRE(r.r != nullptr);
    INFO(sql);
    REQUIRE(SPQresultStatus(r) == SPGRES_COMMAND_OK);
    CHECK(std::string(SPQcmdStatus(r)) == tag);
    CHECK(SPQntuples(r) == 0);
    CHECK(SPQnfields(r) == 0);
}
void scalar_result(SPGresult *r, const char *value, const char *tag = "SELECT 1") {
    REQUIRE(r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
    CHECK(std::string(SPQcmdStatus(r)) == tag);
    REQUIRE(SPQntuples(r) == 1);
    REQUIRE(SPQnfields(r) == 1);
    CHECK(SPQgetisnull(r, 0, 0) == 0);
    CHECK(std::string(SPQgetvalue(r, 0, 0)) == value);
}
void scalar(SPGconn *c, const char *sql, const char *value, const char *tag = "SELECT 1") {
    Result r(SPQexec(c, sql));
    INFO(sql);
    scalar_result(r, value, tag);
}
void failure(SPGconn *c, const char *sql, const char *state, const char *message) {
    Result r(SPQexec(c, sql));
    REQUIRE(r.r != nullptr);
    INFO(sql);
    CHECK(SPQresultStatus(r) == SPGRES_FATAL_ERROR);
    const char *s = SPQresultErrorField(r, 'C'), *m = SPQresultErrorField(r, 'M');
    REQUIRE(s != nullptr);
    REQUIRE(m != nullptr);
    CHECK(std::string(s) == state);
    CHECK(std::string(m) == message);
}
void missing(SPGconn *c, const char *table) {
    const std::string sql = std::string("SELECT * FROM ") + table;
    const std::string message = std::string("relation \"") + table + "\" does not exist";
    failure(c, sql.c_str(), "42P01", message.c_str());
}
std::string refusal(const Cluster &cluster, int count) {
    return "cluster \"" + cluster.host + ":5432\" has " + std::to_string(count) + " open connections";
}
void drop_refused(const Cluster &cluster, int count, const char *port = "5432",
                  const char *host = nullptr) {
    char buf[256];
    CHECK(SPQXclusterDrop(host ? host : cluster.host.c_str(), port, buf, sizeof buf) == 0);
    CHECK(std::string(buf) == refusal(cluster, count));
}
void reset_failure(SPGconn *c, const char *message) {
    CHECK(SPQXreset(c) == 0);
    const std::string error = SPQerrorMessage(c);
    CHECK(error == message);
}
void finish(Conn &c) { SPQfinish(c.c); c.c = nullptr; }
// Also used after fork: no doctest assertions or Go calls other than the guarded API.
bool buffer_case(const char *host, const char *port, const char *message, int capacity) {
    std::array<char, 512> bytes;
    bytes.fill('#');
    if (SPQXclusterDrop(host, port, bytes.data() + 8, capacity) != 0) return false;
    const size_t written = capacity > 0 ? std::min(std::strlen(message), size_t(capacity - 1)) : 0;
    for (size_t i = 0; i < bytes.size(); ++i) {
        char expected = '#';
        if (capacity > 0 && i >= 8 && i < 8 + written) expected = message[i - 8];
        if (capacity > 0 && i == 8 + written) expected = '\0';
        if (bytes[i] != expected) return false;
    }
    return true;
}
struct PreparedCleanup {
    SPGconn *c;
    bool armed = true;
    ~PreparedCleanup() {
        if (armed) { Result r(SPQexec(c, "ROLLBACK PREPARED 'control_reset_guard'")); }
    }
};
}

TEST_CASE("control: drop refused while connected") {
    Cluster cluster("control-refused");
    Conn a(cluster), b(cluster);
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    command(a, "CREATE TABLE control_drop (v int)", "CREATE TABLE");
    command(a, "INSERT INTO control_drop VALUES (11)", "INSERT 0 1");
    const int apid = SPQbackendPID(a), bpid = SPQbackendPID(b);
    const int asocket = SPQsocket(a), bsocket = SPQsocket(b);
    drop_refused(cluster, 2);
    drop_refused(cluster, 2, nullptr);
    drop_refused(cluster, 2, "");
    const std::string aliases = cluster.host + ",ignored";
    drop_refused(cluster, 2, "5432,5433", aliases.c_str());
    CHECK(SPQXclusterDrop(cluster.host.c_str(), "5433", nullptr, 0) == 1);
    CHECK(SPQstatus(a) == SPQ_CONNECTION_OK);
    CHECK(SPQstatus(b) == SPQ_CONNECTION_OK);
    CHECK(SPQbackendPID(a) == apid);
    CHECK(SPQbackendPID(b) == bpid);
    CHECK(SPQsocket(a) == asocket);
    CHECK(SPQsocket(b) == bsocket);
    scalar(a, "SELECT v FROM control_drop", "11");
    scalar(b, "SELECT v FROM control_drop", "11");
    finish(b);
    drop_refused(cluster, 1);
    scalar(a, "SELECT v FROM control_drop", "11");
}

TEST_CASE("control: drop") {
    Cluster cluster("control-drop");
    Conn old(cluster);
    REQUIRE(SPQstatus(old) == SPQ_CONNECTION_OK);
    command(old, "CREATE TABLE control_drop (v int)", "CREATE TABLE");
    command(old, "INSERT INTO control_drop VALUES (11)", "INSERT 0 1");
    finish(old);
    CHECK(SPQXclusterDrop(cluster.host.c_str(), "5432", nullptr, 0) == 1);
    Conn fresh(cluster);
    REQUIRE(SPQstatus(fresh) == SPQ_CONNECTION_OK);
    missing(fresh, "control_drop");
    scalar(fresh, "SELECT 1", "1");
}

TEST_CASE("control: drop unknown") {
    Cluster cluster("control-unknown");
    for (int i = 0; i < 2; ++i)
        CHECK(SPQXclusterDrop(cluster.host.c_str(), "5432", nullptr, 0) == 1);
    Cluster defaults("control-default-scope");
    defaults.host = "localhost";
    Conn c(defaults);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    for (const char *empty : {static_cast<const char *>(nullptr), ""}) {
        char buf[256];
        CHECK(SPQXclusterDrop(empty, empty, buf, sizeof buf) == 0);
        CHECK(std::string(buf) == refusal(defaults, 1));
    }
    finish(c);
    CHECK(SPQXclusterDrop(nullptr, nullptr, nullptr, 0) == 1);
    CHECK(SPQXclusterDrop("", "", nullptr, 0) == 1);
}

TEST_CASE("control: small buffer") {
    Cluster cluster("control-buffer");
    Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const std::string live = refusal(cluster, 1);
    for (int repeat = 0; repeat < 8; ++repeat) {
        for (const char *port : {"5432", "bad"}) {
            const std::string message = std::string(port) == "bad" ? "invalid port number: \"bad\"" : live;
            for (int capacity : {1, 2, 7, int(message.size() + 1), 256, 0, -1})
                CHECK(buffer_case(cluster.host.c_str(), port, message.c_str(), capacity));
            for (int capacity : {256, 0, -1})
                CHECK(SPQXclusterDrop(cluster.host.c_str(), port, nullptr, capacity) == 0);
        }
    }
    CHECK(SPQXclusterDrop("t-control-buffer-unknown", "5432", nullptr, 0) == 1);
}

TEST_CASE("control: reset") {
    Cluster cluster("control-reset");
    Conn a(cluster), b(cluster), postgres(cluster, "dbname=postgres user=alice");
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(postgres) == SPQ_CONNECTION_OK);
    command(a, "CREATE TABLE control_reset (v int)", "CREATE TABLE");
    command(a, "INSERT INTO control_reset VALUES (11)", "INSERT 0 1");
    command(a, "CREATE TEMP TABLE control_temp (v int)", "CREATE TABLE");
    command(a, "INSERT INTO control_temp VALUES (22)", "INSERT 0 1");
    command(a, "PREPARE control_stmt AS SELECT 33", "PREPARE");
    command(a, "CREATE ROLE control_retained_role", "CREATE ROLE");
    command(a, "SET application_name = 'control-retained'", "SET");
    command(postgres, "CREATE TABLE control_other (v int)", "CREATE TABLE");
    command(postgres, "INSERT INTO control_other VALUES (44)", "INSERT 0 1");
    Result retained(SPQexec(a, "SELECT v FROM control_reset"));
    scalar_result(retained, "11");
    command(b, "BEGIN", "BEGIN");
    scalar(b, "SELECT v FROM control_reset", "11");
    SPGconn *identity = a.c;
    const int pid = SPQbackendPID(a), socket = SPQsocket(a);
    const std::string db = SPQdb(a), user = SPQuser(a);
    REQUIRE(SPQXreset(a) == 1);
    CHECK(a.c == identity);
    CHECK(SPQstatus(a) == SPQ_CONNECTION_OK);
    CHECK(SPQbackendPID(a) == pid);
    CHECK(SPQsocket(a) == socket);
    CHECK(std::string(SPQdb(a)) == db);
    CHECK(std::string(SPQuser(a)) == user);
    scalar(a, "SHOW application_name", "control-retained", "SHOW");
    missing(a, "control_reset");
    scalar(a, "SELECT v FROM control_temp", "22");
    scalar(a, "EXECUTE control_stmt", "33");
    scalar(a, "SELECT rolname FROM pg_roles WHERE rolname = 'control_retained_role'", "control_retained_role");
    scalar(postgres, "SELECT v FROM control_other", "44");
    scalar_result(retained, "11");
    failure(b, "SELECT 1", "XX000", "stuntgres: catalog replaced before publication");
    failure(b, "SELECT 2", "XX000", "stuntgres: catalog replaced before publication");
    command(b, "ROLLBACK", "ROLLBACK");
    scalar(b, "SELECT 1", "1");
    missing(b, "control_reset");
}

TEST_CASE("control: reset in a transaction") {
    Cluster cluster("control-tx");
    Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    command(c, "CREATE TABLE control_tx (v int)", "CREATE TABLE");
    command(c, "INSERT INTO control_tx VALUES (11)", "INSERT 0 1");
    for (bool failed : {false, true}) {
        command(c, "BEGIN", "BEGIN");
        if (failed) failure(c, "SELECT missing_column FROM control_tx", "42703", "column \"missing_column\" does not exist");
        reset_failure(c, tx_error);
        command(c, "ROLLBACK", "ROLLBACK");
        scalar(c, "SELECT v FROM control_tx", "11");
    }
}

TEST_CASE("control: reset busy") {
    Cluster cluster("control-busy");
    Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    command(c, "CREATE TABLE control_busy (v int)", "CREATE TABLE");
    command(c, "INSERT INTO control_busy VALUES (11)", "INSERT 0 1");
    for (bool transaction : {false, true}) {
        if (transaction) command(c, "BEGIN", "BEGIN");
        REQUIRE(SPQsendQuery(c, "SELECT 1") == 1);
        reset_failure(c, busy_error);
        Result r(SPQgetResult(c));
        scalar_result(r, "1");
        CHECK(SPQgetResult(c) == nullptr);
        if (transaction) {
            reset_failure(c, tx_error);
            command(c, "ROLLBACK", "ROLLBACK");
        }
        scalar(c, "SELECT v FROM control_busy", "11");
    }
}

TEST_CASE("control: reset failure atomicity") {
    Cluster cluster("control-atomic");
    Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    command(c, "CREATE TABLE control_atomic (v int)", "CREATE TABLE");
    command(c, "INSERT INTO control_atomic VALUES (55)", "INSERT 0 1");
    command(c, "BEGIN", "BEGIN");
    command(c, "INSERT INTO control_atomic VALUES (66)", "INSERT 0 1");
    command(c, "PREPARE TRANSACTION 'control_reset_guard'", "PREPARE TRANSACTION");
    PreparedCleanup cleanup{c};
    SPQsetErrorVerbosity(c, SPQERRORS_SQLSTATE);
    const int pid = SPQbackendPID(c), socket = SPQsocket(c);
    reset_failure(c, "stuntgres: cannot replace catalog while prepared transactions exist\n");
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK);
    CHECK(SPQbackendPID(c) == pid);
    CHECK(SPQsocket(c) == socket);
    scalar(c, "SELECT v FROM control_atomic ORDER BY v", "55");
    command(c, "ROLLBACK PREPARED 'control_reset_guard'", "ROLLBACK PREPARED");
    cleanup.armed = false;
    scalar(c, "SELECT v FROM control_atomic", "55");
    REQUIRE(SPQXreset(c) == 1);
    missing(c, "control_atomic");
}

TEST_CASE("control: null") {
    Cluster cluster("control-null");
    CHECK(SPQXreset(nullptr) == 0);
    SPGconn *bad = SPQconnectdb("host='unterminated");
    REQUIRE(bad != nullptr);
    struct Finish { SPGconn *c; ~Finish() { SPQfinish(c); } } cleanup{bad};
    REQUIRE(SPQstatus(bad) == SPQ_CONNECTION_BAD);
    reset_failure(bad, "no connection to the server\n");
}

TEST_CASE("control: fork guards") {
    Cluster cluster("control-fork");
    Conn c(cluster);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    command(c, "CREATE TABLE control_fork (v int)", "CREATE TABLE");
    command(c, "INSERT INTO control_fork VALUES (11)", "INSERT 0 1");
    const int pid = SPQbackendPID(c), socket = SPQsocket(c);
    const pid_t child = fork();
    REQUIRE(child >= 0);
    if (child == 0) {
        alarm(10);
        if (SPQXreset(c) != 0) _exit(1);
        for (int capacity : {1, 2, 7, 256, 0, -1})
            if (!buffer_case(cluster.host.c_str(), "5432", child_error, capacity)) _exit(2);
        for (int capacity : {256, 0, -1})
            if (SPQXclusterDrop(cluster.host.c_str(), "5432", nullptr, capacity) != 0) _exit(3);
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
    scalar(c, "SELECT v FROM control_fork", "11");
    drop_refused(cluster, 1);
}

TEST_CASE("control: threads") {
    Cluster cluster("control-threads");
    std::array<bool, 2> ok{{false, false}};
    auto worker = [&](size_t index) {
        try {
            Cluster isolated((cluster.host + "-" + std::to_string(index)).c_str());
            Conn c(isolated);
            auto exec = [&](const char *sql, SPQExecStatusType status, const char *tag) {
                Result r(SPQexec(c, sql));
                return r.r && SPQresultStatus(r) == status && std::string(SPQcmdStatus(r)) == tag;
            };
            if (SPQstatus(c) != SPQ_CONNECTION_OK ||
                !exec("CREATE TABLE control_thread (v int)", SPGRES_COMMAND_OK, "CREATE TABLE") ||
                !exec("INSERT INTO control_thread VALUES (77)", SPGRES_COMMAND_OK, "INSERT 0 1") ||
                SPQXreset(c) != 1 || SPQstatus(c) != SPQ_CONNECTION_OK) return;
            {
                Result r(SPQexec(c, "SELECT * FROM control_thread"));
                if (!r.r || SPQresultStatus(r) != SPGRES_FATAL_ERROR) return;
                const char *s = SPQresultErrorField(r, 'C'), *m = SPQresultErrorField(r, 'M');
                if (!s || !m || std::string(s) != "42P01" ||
                    std::string(m) != "relation \"control_thread\" does not exist") return;
            }
            if (!exec("CREATE TABLE control_thread (v int)", SPGRES_COMMAND_OK, "CREATE TABLE") ||
                !exec("INSERT INTO control_thread VALUES (88)", SPGRES_COMMAND_OK, "INSERT 0 1")) return;
            {
                Result r(SPQexec(c, "SELECT v FROM control_thread"));
                if (!r.r || SPQresultStatus(r) != SPGRES_TUPLES_OK ||
                    std::string(SPQcmdStatus(r)) != "SELECT 1" || SPQntuples(r) != 1 ||
                    SPQnfields(r) != 1 || SPQgetisnull(r, 0, 0) ||
                    std::string(SPQgetvalue(r, 0, 0)) != "88") return;
            }
            finish(c);
            ok[index] = SPQXclusterDrop(isolated.host.c_str(), "5432", nullptr, 0) == 1;
        } catch (...) { ok[index] = false; }
    };
    std::thread first(worker, 0);
    struct Join { std::thread &t; ~Join() { if (t.joinable()) t.join(); } } join{first};
    std::thread second(worker, 1);
    first.join();
    second.join();
    CHECK(ok[0]);
    CHECK(ok[1]);
}
