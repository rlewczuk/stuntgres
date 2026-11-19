#include <array>
#include <cerrno>
#include <chrono>
#include <csignal>
#include <cstdio>
#include <cstring>
#include <memory>
#include <ostream>
#include <thread>
#include <sys/wait.h>
#include <unistd.h>
#include "spqtest.h"

namespace {
using Connection = std::unique_ptr<SPGconn, decltype(&SPQfinish)>;
using Cancel = std::unique_ptr<SPGcancel, decltype(&SPQfreeCancel)>;
using Clock = std::chrono::steady_clock;
Connection own(SPGconn *c) { return Connection(c, SPQfinish); }
void text(const char *actual, const std::string &expected) {
    REQUIRE(actual != nullptr);
    CHECK(std::string(actual) == expected);
}
void connected(SPGconn *c, const std::string &host, const char *db, const char *user) {
    REQUIRE(c != nullptr);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    text(SPQhost(c), host);
    text(SPQdb(c), db);
    text(SPQuser(c), user);
    text(SPQport(c), "5432");
}
void value(SPGresult *r, const char *expected) {
    REQUIRE(r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(r) == 1);
    REQUIRE(SPQnfields(r) == 1);
    REQUIRE(SPQgetisnull(r, 0, 0) == 0);
    text(SPQgetvalue(r, 0, 0), expected);
}
void query(SPGconn *c, const char *sql, const char *expected) {
    spqtest::Result r(SPQexec(c, sql));
    value(r, expected);
}
void command(SPGconn *c, const char *sql) {
    spqtest::Result r(SPQexec(c, sql));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_COMMAND_OK);
}
SPGresult *next(SPGconn *c, Clock::time_point deadline) {
    while (SPQisBusy(c)) {
        auto left = std::chrono::duration_cast<std::chrono::milliseconds>(deadline - Clock::now()).count();
        REQUIRE(left > 0);
        pollfd p{SPQsocket(c), POLLIN, 0};
        REQUIRE(p.fd >= 0);
        int rc = poll(&p, 1, static_cast<int>(left));
        if (rc < 0 && errno == EINTR) continue;
        REQUIRE(rc == 1);
        REQUIRE(SPQconsumeInput(c) == 1);
    }
    REQUIRE(Clock::now() < deadline);
    return SPQgetResult(c);
}
void drained(SPGconn *c, Clock::time_point deadline) {
    spqtest::Result end(next(c, deadline));
    REQUIRE(end.r == nullptr);
    REQUIRE(SPQtransactionStatus(c) == SPQTRANS_IDLE);
}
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
    ~StderrCapture() {
        std::fflush(stderr);
        if (saved >= 0) { dup2(saved, STDERR_FILENO); close(saved); }
        if (file) std::fclose(file);
    }
    std::string contents() {
        std::fflush(stderr);
        std::rewind(file);
        std::string result;
        char buffer[512];
        size_t n;
        while ((n = std::fread(buffer, 1, sizeof buffer, file)) != 0) result.append(buffer, n);
        return result;
    }
};
struct Notice {
    std::thread::id thread;
    std::string message, code;
    int calls = 0;
    bool valid = true;
};
void receive(void *arg, const SPGresult *r) {
    auto &n = *static_cast<Notice *>(arg);
    n.thread = std::this_thread::get_id();
    ++n.calls;
    const char *message = SPQresultErrorField(r, SPG_DIAG_MESSAGE_PRIMARY);
    const char *code = SPQresultErrorField(r, SPG_DIAG_SQLSTATE);
    n.valid = n.valid && message && code;
    if (message) n.message = message;
    if (code) n.code = code;
}
}  // namespace

TEST_CASE("connect async: params") {
    spqtest::Cluster cluster("connect-params");
    for (bool start : {false, true}) {
        auto make = [&](const char *const *keys, const char *const *values, int expand) {
            return own(start ? SPQconnectStartParams(keys, values, expand) :
                               SPQconnectdbParams(keys, values, expand));
        };
        const char *keys[] = {"host", "dbname", "user", nullptr};
        const char *values[] = {cluster.host.c_str(), "app", "alice"};
        auto c = make(keys, values, 0);
        connected(c.get(), cluster.host, "app", "alice");
        for (int expand : {0, 1}) {
            const char *v[] = {cluster.host.c_str(), "user=bob dbname=d2", "alice"};
            auto literal = make(keys, v, expand);
            connected(literal.get(), cluster.host, expand ? "d2" : "user=bob dbname=d2", "alice");
        }
        const char *ordered[] = {"host", "user", "dbname", "user", "user", "user", nullptr};
        const char *v[] = {cluster.host.c_str(), "earlier", "user=bob dbname=d2", nullptr, "", "last"};
        auto last = make(ordered, v, 1);
        connected(last.get(), cluster.host, "d2", "last");
        const char *before[] = {"host", "user", "dbname", nullptr};
        auto expanded = make(before, v, 1);
        connected(expanded.get(), cluster.host, "d2", "bob");
        const std::string uriInfo = "postgresql://bob@" + cluster.host + "/d3";
        const char *uri[] = {cluster.host.c_str(), uriInfo.c_str(), "alice"};
        auto u = make(keys, uri, 1);
        connected(u.get(), cluster.host, "d3", "alice");
        const char *twice[] = {"host", "dbname", "dbname", nullptr};
        const char *two[] = {cluster.host.c_str(), "app", "user=bob dbname=d2"};
        auto second = make(twice, two, 1);
        connected(second.get(), cluster.host, "user=bob dbname=d2", "postgres");
        const char *ignored[] = {"host", "user", "dbname", "user", nullptr};
        const char *empty[] = {cluster.host.c_str(), nullptr, "app", "alice"};
        auto continued = make(ignored, empty, 0);
        connected(continued.get(), cluster.host, "app", "alice");
        auto defaults = make(nullptr, nullptr, 0);
        connected(defaults.get(), "localhost", "postgres", "postgres");
        auto nilvalues = make(keys, nullptr, 0);
        connected(nilvalues.get(), "localhost", "postgres", "postgres");
        const char *emptykeys[] = {"", "host", nullptr};
        const char *emptyvals[] = {nullptr, cluster.host.c_str()};
        auto emptykey = make(emptykeys, emptyvals, 0);
        connected(emptykey.get(), cluster.host, "postgres", "postgres");
        for (const char *badkey : {"x", "dbname", "port"}) {
            const char *badkeys[] = {"host", badkey, nullptr};
            const char *badvalues[] = {cluster.host.c_str(), std::strcmp(badkey, "dbname") == 0 ? "user='" :
                                      std::strcmp(badkey, "port") == 0 ? "0" : "y"};
            auto bad = make(badkeys, badvalues, 1);
            REQUIRE(bad != nullptr);
            CHECK(SPQstatus(bad.get()) == SPQ_CONNECTION_BAD);
            if (std::strcmp(badkey, "x") == 0) text(SPQerrorMessage(bad.get()), "invalid connection option \"x\"\n");
            if (std::strcmp(badkey, "dbname") == 0)
                text(SPQerrorMessage(bad.get()), "unterminated quoted string in connection info string\n");
        }
    }
}

TEST_CASE("connect async: start and poll") {
    spqtest::Cluster cluster("connect-start");
    const char *keys[] = {"host", "dbname", "user", nullptr};
    const char *values[] = {cluster.host.c_str(), "app", "alice"};
    for (bool params : {false, true}) {
        auto c = own(params ? SPQconnectStartParams(keys, values, 0) : SPQconnectStart(cluster.conninfo().c_str()));
        connected(c.get(), cluster.host, "app", "alice");
        pollfd p{SPQsocket(c.get()), POLLOUT, 0};
        REQUIRE(p.fd >= 0);
        REQUIRE(poll(&p, 1, 1000) == 1);
        CHECK((p.revents & POLLOUT) != 0);
        for (int i = 0; i < 3; ++i) CHECK(SPQconnectPoll(c.get()) == SPGRES_POLLING_OK);
    }
    auto bad = own(SPQconnectStart("nonsense"));
    REQUIRE(bad != nullptr);
    CHECK(SPQstatus(bad.get()) == SPQ_CONNECTION_BAD);
    text(SPQerrorMessage(bad.get()), "missing \"=\" after \"nonsense\" in connection info string\n");
    for (int i = 0; i < 3; ++i) CHECK(SPQconnectPoll(bad.get()) == SPGRES_POLLING_FAILED);
    SPQreset(bad.get());
    CHECK(SPQconnectPoll(bad.get()) == SPGRES_POLLING_FAILED);
    CHECK(SPQconnectPoll(nullptr) == SPGRES_POLLING_FAILED);
    SPQreset(nullptr);
    auto defaults = own(SPQconnectStart(nullptr));
    connected(defaults.get(), "localhost", "postgres", "postgres");
}

TEST_CASE("connect async: reset") {
    spqtest::Cluster cluster("connect-reset");
    spqtest::Conn c(cluster, "dbname=app user=alice application_name=original options='-c statement_timeout=1234'");
    REQUIRE(c.c != nullptr);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    SPGconn *original = c.c;
    const int pid = SPQbackendPID(c), socket = SPQsocket(c);
    REQUIRE(pid > 0);
    REQUIRE(socket >= 0);
    command(c, "create table reset_kept(a int)");
    command(c, "insert into reset_kept values (7)");
    command(c, "create temp table reset_temp(a int)");
    command(c, "set application_name to changed");
    command(c, "set statement_timeout to 0");
    REQUIRE(SPQsendQuery(c, "select 99; select 98") == 1);
    REQUIRE(spqtest::wait_readable(c));
    SPQreset(c);
    CHECK(c.c == original);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    CHECK(SPQsocket(c) == socket);
    CHECK(SPQbackendPID(c) > 0);
    CHECK(SPQbackendPID(c) != pid);
    CHECK(SPQtransactionStatus(c) == SPQTRANS_IDLE);
    spqtest::Result stale(SPQgetResult(c));
    REQUIRE(stale.r == nullptr);
    query(c, "select a from reset_kept", "7");
    spqtest::Result missing(SPQexec(c, "select * from reset_temp"));
    REQUIRE(missing.r != nullptr);
    REQUIRE(SPQresultStatus(missing) == SPGRES_FATAL_ERROR);
    text(SPQresultErrorField(missing, SPG_DIAG_SQLSTATE), "42P01");
    text(SPQresultErrorField(missing, SPG_DIAG_MESSAGE_PRIMARY), "relation \"reset_temp\" does not exist");
    query(c, "select 1", "1");
    query(c, "show application_name", "original");
    query(c, "show statement_timeout", "1234ms");
    text(SPQoptions(c), "-c statement_timeout=1234");
}

TEST_CASE("connect async: ping") {
    spqtest::Cluster cluster("connect-ping");
    CHECK(SPQping(cluster.conninfo().c_str()) == SPQPING_OK);
    CHECK(SPQping(nullptr) == SPQPING_OK);
    CHECK(SPQping("") == SPQPING_OK);
    for (const char *bad : {"nonsense", "x=y", "port=0", "port=65536", "port=abc"})
        CHECK(SPQping(bad) == SPQPING_NO_ATTEMPT);
    const char *keys[] = {"host", "dbname", nullptr};
    const char *values[] = {cluster.host.c_str(), "user=bob dbname=d2"};
    CHECK(SPQpingParams(keys, values, 1) == SPQPING_OK);
    CHECK(SPQpingParams(keys, values, 0) == SPQPING_OK);
    CHECK(SPQpingParams(nullptr, nullptr, 0) == SPQPING_OK);
    CHECK(SPQpingParams(keys, nullptr, 0) == SPQPING_OK);
    for (const char *key : {"x", "port", "dbname"}) {
        const char *k[] = {"host", key, nullptr};
        const char *v[] = {cluster.host.c_str(), std::strcmp(key, "dbname") == 0 ? "user='" :
                          std::strcmp(key, "port") == 0 ? "0" : "y"};
        CHECK(SPQpingParams(k, v, 1) == SPQPING_NO_ATTEMPT);
    }
    REQUIRE(SPQXclusterDrop != nullptr);
    char error[256] = {};
    CHECK(SPQXclusterDrop(cluster.host.c_str(), "5432", error, sizeof error) == 1);
}

TEST_CASE("connect async: fork guards") {
    spqtest::Cluster cluster("connect-fork");
    spqtest::Conn c(cluster);
    REQUIRE(c.c != nullptr);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const int socket = SPQsocket(c);
    const std::string info = cluster.conninfo();
    const char *keys[] = {"host", nullptr};
    const char *values[] = {cluster.host.c_str()};
    pid_t child = fork();
    REQUIRE(child >= 0);
    if (child == 0) {
        alarm(10);
        if (SPQconnectPoll(c) != SPGRES_POLLING_FAILED) _exit(11);
        SPQreset(c);
        if (SPQping(info.c_str()) != SPQPING_NO_ATTEMPT || SPQpingParams(keys, values, 0) != SPQPING_NO_ATTEMPT) _exit(12);
        SPGconn *objects[] = {SPQconnectStart(info.c_str()), SPQconnectStartParams(keys, values, 0), SPQconnectdbParams(keys, values, 0)};
        for (SPGconn *object : objects) {
            if (!object || SPQstatus(object) != SPQ_CONNECTION_BAD || SPQsocket(object) != -1) _exit(13);
            SPQfinish(object);
        }
        _exit(0);
    }
    int status = 0;
    pid_t rc;
    do { rc = waitpid(child, &status, 0); } while (rc < 0 && errno == EINTR);
    REQUIRE(rc == child);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQsocket(c) == socket);
    CHECK(SPQstatus(c) == SPQ_CONNECTION_OK);
    query(c, "select 1", "1");
}

TEST_CASE("connect async: notices") {
    spqtest::Cluster cluster("connect-notices");
    const std::string name(80, 'a');
    const std::string message = "identifier \"" + name + "\" will be truncated to \"" + name.substr(0, 63) + "\"";
    const std::string info = cluster.conninfo() + " application_name=" + name;
    const char *keys[] = {"host", "dbname", "user", "application_name", nullptr};
    const char *values[] = {cluster.host.c_str(), "app", "alice", name.c_str()};
    for (int constructor = 0; constructor < 3; ++constructor) {
        StderrCapture capture;
        auto c = own(constructor == 0 ? SPQconnectStart(info.c_str()) : constructor == 1 ?
                     SPQconnectStartParams(keys, values, 0) : SPQconnectdbParams(keys, values, 0));
        REQUIRE(c != nullptr);
        REQUIRE(SPQstatus(c.get()) == SPQ_CONNECTION_OK);
        CHECK(capture.contents().find(message) != std::string::npos);
        text(SPQparameterStatus(c.get(), "application_name"), name.substr(0, 63));
        Notice notice;
        SPQsetNoticeReceiver(c.get(), receive, &notice);
        const auto caller = std::this_thread::get_id();
        SPQreset(c.get());
        REQUIRE(notice.calls == 1);
        CHECK(notice.valid);
        CHECK(notice.thread == caller);
        CHECK(notice.message == message);
        CHECK(notice.code == "42622");
        std::thread migrated([&] { SPQreset(c.get()); });
        const auto migratedID = migrated.get_id();
        migrated.join();
        CHECK(notice.calls == 2);
        CHECK(notice.thread == migratedID);
        CHECK(notice.message == message);
    }
}

TEST_CASE("connect async: reset cancel ownership") {
    spqtest::Cluster cluster("connect-reset-cancel");
    spqtest::Conn c(cluster), observer(cluster);
    REQUIRE(c.c != nullptr);
    REQUIRE(observer.c != nullptr);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(observer) == SPQ_CONNECTION_OK);
    Cancel cancel(SPQgetCancel(c), SPQfreeCancel);
    REQUIRE(cancel != nullptr);
    SPQreset(c);
    REQUIRE(SPQstatus(c) == SPQ_CONNECTION_OK);
    const int pid = SPQbackendPID(c);
    REQUIRE(pid > 0);
    REQUIRE(SPQsendQuery(c, "SELECT pg_sleep(30)") == 1);
    const auto admission = Clock::now() + std::chrono::seconds(3);
    const std::string witness = "select exists (select 1 from pg_stat_activity where pid = " + std::to_string(pid) +
        " and state = 'active' and query = 'SELECT pg_sleep(30)' and wait_event = 'PgSleep')";
    for (;;) {
        REQUIRE(Clock::now() < admission);
        REQUIRE(SPQsendQuery(observer, witness.c_str()) == 1);
        spqtest::Result r(next(observer, admission));
        REQUIRE(r.r != nullptr);
        REQUIRE(SPQresultStatus(r) == SPGRES_TUPLES_OK);
        REQUIRE(SPQntuples(r) == 1);
        REQUIRE(SPQnfields(r) == 1);
        REQUIRE(SPQgetisnull(r, 0, 0) == 0);
        const char *v = SPQgetvalue(r, 0, 0);
        REQUIRE(v != nullptr);
        REQUIRE((std::strcmp(v, "t") == 0 || std::strcmp(v, "f") == 0));
        const bool sleeping = std::strcmp(v, "t") == 0;
        drained(observer, admission);
        if (sleeping) break;
    }
    char error[256] = {};
    REQUIRE(SPQcancel(cancel.get(), error, sizeof error) == 1);
    const auto deadline = Clock::now() + std::chrono::seconds(5);
    spqtest::Result r(next(c, deadline));
    REQUIRE(r.r != nullptr);
    REQUIRE(SPQresultStatus(r) == SPGRES_FATAL_ERROR);
    text(SPQresultErrorField(r, SPG_DIAG_SQLSTATE), "57014");
    text(SPQresultErrorField(r, SPG_DIAG_MESSAGE_PRIMARY), "canceling statement due to user request");
    drained(c, deadline);
    query(c, "select 1", "1");
    SPQfinish(c);
    c.c = nullptr;
    CHECK(SPQcancel(cancel.get(), error, sizeof error) == 1);
}

TEST_CASE("connect async: threads") {
    spqtest::Cluster cluster("connect-threads");
    std::array<bool, 4> outcomes{};
    std::array<std::thread, 4> workers;
    for (size_t i = 0; i < workers.size(); ++i) workers[i] = std::thread([&, i] {
        try {
            const char *keys[] = {"host", "dbname", "user", nullptr};
            const char *values[] = {cluster.host.c_str(), "app", "alice"};
            auto c = own(i % 3 == 0 ? SPQconnectStart(cluster.conninfo().c_str()) : i % 3 == 1 ?
                         SPQconnectStartParams(keys, values, 0) : SPQconnectdbParams(keys, values, 0));
            if (!c || SPQstatus(c.get()) != SPQ_CONNECTION_OK || SPQconnectPoll(c.get()) != SPGRES_POLLING_OK) return;
            const int socket = SPQsocket(c.get()), pid = SPQbackendPID(c.get());
            SPQreset(c.get());
            if (socket < 0 || pid <= 0 || SPQsocket(c.get()) != socket || SPQbackendPID(c.get()) <= 0 ||
                SPQbackendPID(c.get()) == pid || SPQstatus(c.get()) != SPQ_CONNECTION_OK) return;
            spqtest::Result r(SPQexec(c.get(), "select 1"));
            outcomes[i] = r.r && SPQresultStatus(r) == SPGRES_TUPLES_OK && SPQntuples(r) == 1 &&
                SPQnfields(r) == 1 && !SPQgetisnull(r, 0, 0) && SPQgetvalue(r, 0, 0) &&
                std::strcmp(SPQgetvalue(r, 0, 0), "1") == 0 &&
                SPQping(cluster.conninfo().c_str()) == SPQPING_OK && SPQpingParams(keys, values, 0) == SPQPING_OK;
        } catch (...) { outcomes[i] = false; }
    });
    for (auto &worker : workers) worker.join();
    for (bool ok : outcomes) CHECK(ok);
}
