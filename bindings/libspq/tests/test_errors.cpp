#include <cerrno>
#include <cstring>
#include <initializer_list>
#include <ostream>
#include <string>
#include <thread>
#include <vector>
#include <sys/wait.h>
#include <unistd.h>

#include "spqtest.h"
#include "../spq_int.h"

namespace {
const char *syntax_sql = "SELECT * FORM t";
const std::string syntax_default = "ERROR:  syntax error at or near \"FORM\"\nLINE 1: SELECT * FORM t\n                 ^\n";
const std::string syntax_terse = "ERROR:  syntax error at or near \"FORM\" at character 10\n";
const std::string syntax_verbose = "ERROR:  42601: syntax error at or near \"FORM\"\nLINE 1: SELECT * FORM t\n                 ^\n";
const char *notice_sql = "DO $$ BEGIN RAISE NOTICE 'hi'; END $$";

SPGresult *query(SPGconn *c, const char *sql, SPQExecStatusType status = SPGRES_TUPLES_OK) {
    SPGresult *r = SPQexec(c, sql);
    REQUIRE(r != nullptr);
    INFO(sql);
    CHECK(SPQresultStatus(r) == status);
    return r;
}
std::string field(const SPGresult *r, int code) {
    const char *s = SPQresultErrorField(r, code);
    return s ? s : "";
}
std::string formatted(const SPGresult *r, SPGVerbosity v = SPQERRORS_DEFAULT,
                      SPGContextVisibility cv = SPQSHOW_CONTEXT_ERRORS) {
    char *p = SPQresultVerboseErrorMessage(r, v, cv);
    REQUIRE(p != nullptr);
    std::string s(p);
    SPQfreemem(p);
    return s;
}
std::string real_verbose(const SPGresult *r) {
    std::string expected = syntax_verbose;
    const std::string f = field(r, 'F'), l = field(r, 'L'), routine = field(r, 'R');
    if (!f.empty() && !l.empty())
        expected += "LOCATION:  " + (routine.empty() ? "" : routine + ", ") + f + ":" + l + "\n";
    return expected;
}
struct Fixture {
    std::vector<spq_errfield> fields;
    spg_result r{};
    Fixture(std::initializer_list<std::pair<char, const char *>> values,
            SPQExecStatusType status = SPGRES_FATAL_ERROR, const char *sql = "") {
        for (const auto &v : values) fields.push_back({v.first, const_cast<char *>(v.second)});
        r.status = status;
        r.client_encoding = 6;
        r.errQuery = const_cast<char *>(sql);
        r.errFields = fields.data();
        r.nerrFields = static_cast<int>(fields.size());
    }
};
struct Event {
    std::string text, primary, severity, localized, context;
    SPQExecStatusType status = SPGRES_EMPTY_QUERY;
    std::thread::id thread;
    bool before_return = false;
    void *arg = nullptr;
};
struct Capture {
    std::vector<Event> events;
    bool returned = false, failed = false, reentry_ok = true;
    SPGconn *other = nullptr;
};
void receiver(void *arg, const SPGresult *r) noexcept {
    auto &c = *static_cast<Capture *>(arg);
    try {
        c.events.push_back({SPQresultErrorMessage(r), field(r, 'M'), field(r, 'S'),
                            field(r, 'V'), field(r, 'W'), SPQresultStatus(r),
                            std::this_thread::get_id(), !c.returned, arg});
        if (c.other) {
            SPGresult *nested = SPQexec(c.other, "SELECT 1");
            const bool ok = nested && SPQresultStatus(nested) == SPGRES_TUPLES_OK &&
                SPQntuples(nested) == 1 && SPQnfields(nested) == 1 &&
                std::strcmp(SPQgetvalue(nested, 0, 0), "1") == 0;
            SPQclear(nested);
            c.reentry_ok = c.reentry_ok && ok;
        }
    } catch (...) { c.failed = true; }
}
void receiver_b(void *arg, const SPGresult *r) noexcept { receiver(arg, r); }
void processor(void *arg, const char *text) noexcept {
    auto &c = *static_cast<Capture *>(arg);
    try {
        Event e;
        e.text = text; e.thread = std::this_thread::get_id();
        e.before_return = !c.returned; e.arg = arg;
        c.events.push_back(e);
    } catch (...) { c.failed = true; }
}
void processor_b(void *arg, const char *text) noexcept { processor(arg, text); }
void raise_notice(SPGconn *c, Capture &capture, const char *sql = notice_sql,
                  SPQExecStatusType status = SPGRES_COMMAND_OK) {
    capture.returned = false;
    spqtest::Result r(query(c, sql, status));
    capture.returned = true;
    CHECK_FALSE(capture.failed);
}
void check_callback(const Capture &c, size_t count) {
    CHECK_FALSE(c.failed);
    REQUIRE(c.events.size() == count);
    for (const auto &e : c.events) {
        CHECK(e.arg == &c);
        CHECK(e.thread == std::this_thread::get_id());
        CHECK(e.before_return);
    }
}
}

TEST_CASE("errors: fields") {
    spqtest::Cluster cluster("errors-fields");
    spqtest::Conn conn(cluster);
    spqtest::Result r(query(conn, syntax_sql, SPGRES_FATAL_ERROR));
    CHECK(field(r, SPG_DIAG_SQLSTATE) == "42601");
    CHECK(field(r, SPG_DIAG_SEVERITY) == "ERROR");
    CHECK(field(r, SPG_DIAG_MESSAGE_PRIMARY) == "syntax error at or near \"FORM\"");
    CHECK(field(r, SPG_DIAG_STATEMENT_POSITION) == "10");
    CHECK(SPQresultErrorField(r, '?') == nullptr);
    CHECK(SPQresultErrorField(nullptr, 'M') == nullptr);
    const char *state = SPQresultErrorField(r, 'C'), *primary = SPQresultErrorField(r, 'M');
    REQUIRE(state != nullptr); REQUIRE(primary != nullptr);
    { spqtest::Result next(query(conn, "SELECT 1")); }
    CHECK(SPQresultErrorField(r, 'C') == state);
    SPQfinish(conn); conn.c = nullptr;
    bool good = false;
    std::thread reader([&] {
        good = SPQresultErrorField(r, 'C') == state && std::strcmp(state, "42601") == 0 &&
            SPQresultErrorField(r, 'M') == primary &&
            std::strcmp(primary, "syntax error at or near \"FORM\"") == 0;
    });
    reader.join();
    CHECK(good);
    Fixture duplicate{{{'M', "first"}, {'C', "42601"}, {'M', "last"}}};
    char *last = duplicate.fields[2].value;
    CHECK(SPQresultErrorField(&duplicate.r, 'M') == last);
    CHECK(field(&duplicate.r, 'M') == "last");
    CHECK(SPQresultErrorField(&duplicate.r, '?') == nullptr);
    CHECK(std::strcmp(duplicate.fields[0].value, "first") == 0);
    CHECK(duplicate.r.nerrFields == 3);
}

TEST_CASE("errors: verbose message") {
    spqtest::Cluster cluster("errors-verbose");
    spqtest::Conn conn(cluster);
    spqtest::Result r(query(conn, syntax_sql, SPGRES_FATAL_ERROR));
    CHECK(formatted(r, SPQERRORS_TERSE) == syntax_terse);
    CHECK(formatted(r) == syntax_default);
    CHECK(formatted(r, SPQERRORS_SQLSTATE) == "ERROR:  42601\n");
    CHECK(formatted(r, SPQERRORS_VERBOSE) == real_verbose(r));
    Fixture syntax{{{'S', "ERROR"}, {'V', "ERROR"}, {'C', "42601"},
        {'M', "syntax error at or near \"FORM\""}, {'P', "10"}, {'F', "scan.l"},
        {'L', "1244"}, {'R', "scanner_yyerror"}}, SPGRES_FATAL_ERROR, syntax_sql};
    CHECK(formatted(&syntax.r, SPQERRORS_VERBOSE) == syntax_verbose + "LOCATION:  scanner_yyerror, scan.l:1244\n");
    CHECK(formatted(nullptr) == "PGresult is not an error result\n");
    { spqtest::Result ok(query(conn, "SELECT 1"));
      CHECK(formatted(ok) == "PGresult is not an error result\n"); }
    for (auto status : {SPGRES_FATAL_ERROR, SPGRES_NONFATAL_ERROR}) {
        Fixture fallback({}, status);
        CHECK(formatted(&fallback.r) == "no error message available\n");
        fallback.r.errMsg = const_cast<char *>("");
        CHECK(formatted(&fallback.r) == "no error message available\n");
        fallback.r.errMsg = const_cast<char *>("client failure\n");
        char *copy = SPQresultVerboseErrorMessage(&fallback.r, SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_ERRORS);
        REQUIRE(copy != nullptr);
        CHECK(copy != fallback.r.errMsg);
        CHECK(std::strcmp(copy, "client failure\n") == 0);
        SPQfreemem(copy);
    }
    Fixture context{{{'S', "NOTICE"}, {'C', "00000"}, {'M', "hello"},
        {'W', "PL/pgSQL function f() line 3 at RAISE"}}, SPGRES_NONFATAL_ERROR};
    const std::string context_line = "CONTEXT:  PL/pgSQL function f() line 3 at RAISE\n";
    for (auto cv : {SPQSHOW_CONTEXT_ERRORS, SPQSHOW_CONTEXT_NEVER, SPQSHOW_CONTEXT_ALWAYS}) {
        CHECK(formatted(&context.r, SPQERRORS_DEFAULT, cv) ==
            "NOTICE:  hello\n" + (cv == SPQSHOW_CONTEXT_ALWAYS ? context_line : ""));
        CHECK(formatted(&context.r, SPQERRORS_TERSE, cv) == "NOTICE:  hello\n");
        CHECK(formatted(&context.r, SPQERRORS_SQLSTATE, cv) == "NOTICE:  00000\n");
    }
    context.r.status = SPGRES_FATAL_ERROR; context.fields[0].value = const_cast<char *>("ERROR");
    CHECK(formatted(&context.r) == "ERROR:  hello\n" + context_line);
    CHECK(formatted(&context.r, SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_NEVER) == "ERROR:  hello\n");
    CHECK(formatted(&context.r, SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_ALWAYS) == "ERROR:  hello\n" + context_line);
    Fixture detail{{{'S', "ERROR"}, {'C', "23505"}, {'M', "duplicate key value violates unique constraint \"t_pkey\""},
        {'D', "Key (id)=(1) already exists."}, {'s', "public"}, {'t', "t"}, {'n', "t_pkey"}}};
    CHECK(formatted(&detail.r) == "ERROR:  duplicate key value violates unique constraint \"t_pkey\"\nDETAIL:  Key (id)=(1) already exists.\n");
    CHECK(formatted(&detail.r, SPQERRORS_VERBOSE) == "ERROR:  23505: duplicate key value violates unique constraint \"t_pkey\"\nDETAIL:  Key (id)=(1) already exists.\nSCHEMA NAME:  public\nTABLE NAME:  t\nCONSTRAINT NAME:  t_pkey\n");
    Fixture internal{{{'S', "ERROR"}, {'C', "42703"}, {'M', "column \"nope\" does not exist"},
        {'p', "8"}, {'q', "SELECT nope"}, {'W', "PL/pgSQL function f() line 3 at SQL statement"}}};
    CHECK(formatted(&internal.r) == "ERROR:  column \"nope\" does not exist\nLINE 1: SELECT nope\n               ^\nQUERY:  SELECT nope\nCONTEXT:  PL/pgSQL function f() line 3 at SQL statement\n");
    char *a = SPQresultVerboseErrorMessage(r, SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_ERRORS);
    char *b = SPQresultVerboseErrorMessage(r, SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_ERRORS);
    REQUIRE(a != nullptr); REQUIRE(b != nullptr);
    CHECK(a != b);
    SPQclear(r); r.r = nullptr;
    SPQfinish(conn); conn.c = nullptr;
    CHECK(std::string(a) == syntax_default);
    SPQfreemem(a);
    CHECK(std::string(b) == syntax_default);
    SPQfreemem(b);
}

TEST_CASE("errors: verbosity setters") {
    spqtest::Cluster cluster("errors-settings");
    spqtest::Conn conn(cluster);
    spqtest::Result old(query(conn, syntax_sql, SPGRES_FATAL_ERROR));
    auto previous = SPQERRORS_DEFAULT;
    for (auto mode : {SPQERRORS_TERSE, SPQERRORS_VERBOSE, SPQERRORS_SQLSTATE, SPQERRORS_DEFAULT}) {
        CHECK(SPQsetErrorVerbosity(conn, mode) == previous);
        spqtest::Result r(query(conn, syntax_sql, SPGRES_FATAL_ERROR));
        const std::string expected = mode == SPQERRORS_TERSE ? syntax_terse :
            mode == SPQERRORS_VERBOSE ? real_verbose(r) :
            mode == SPQERRORS_SQLSTATE ? "ERROR:  42601\n" : syntax_default;
        CHECK(std::string(SPQresultErrorMessage(r)) == expected);
        previous = mode;
    }
    { spqtest::Result setup(query(conn, "CREATE FUNCTION error_context() RETURNS void LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'boom'; END $$", SPGRES_COMMAND_OK)); }
    auto prior = SPQSHOW_CONTEXT_ERRORS;
    for (auto cv : {SPQSHOW_CONTEXT_NEVER, SPQSHOW_CONTEXT_ALWAYS, SPQSHOW_CONTEXT_ERRORS}) {
        CHECK(SPQsetErrorContextVisibility(conn, cv) == prior);
        spqtest::Result r(query(conn, "SELECT error_context()", SPGRES_FATAL_ERROR));
        const std::string w = field(r, 'W');
        CHECK_FALSE(w.empty());
        CHECK(w.find("error_context()") != std::string::npos);
        CHECK(w.find("RAISE") != std::string::npos);
        CHECK(std::string(SPQresultErrorMessage(r)) == "ERROR:  boom\n" +
            (cv == SPQSHOW_CONTEXT_NEVER ? "" : "CONTEXT:  " + w + "\n"));
        CHECK(formatted(r, SPQERRORS_TERSE, SPQSHOW_CONTEXT_ALWAYS) == "ERROR:  boom\n");
        CHECK(formatted(r, SPQERRORS_SQLSTATE, SPQSHOW_CONTEXT_ALWAYS) == "ERROR:  P0001\n");
        prior = cv;
    }
    CHECK(SPQsetErrorVerbosity(conn, SPQERRORS_DEFAULT) == SPQERRORS_DEFAULT);
    CHECK(SPQsetErrorContextVisibility(conn, SPQSHOW_CONTEXT_ERRORS) == SPQSHOW_CONTEXT_ERRORS);
    CHECK(std::string(SPQresultErrorMessage(old)) == syntax_default);
}

TEST_CASE("errors: receiver") {
    spqtest::Cluster cluster("errors-receiver");
    spqtest::Conn conn(cluster), other(cluster);
    Capture capture; capture.other = other;
    SPQsetNoticeReceiver(conn, receiver, &capture);
    raise_notice(conn, capture);
    check_callback(capture, 1);
    CHECK(capture.reentry_ok);
    CHECK(capture.events[0].status == SPGRES_NONFATAL_ERROR);
    CHECK(capture.events[0].text == "NOTICE:  hi\n");
    CHECK(capture.events[0].primary == "hi");
    CHECK(capture.events[0].severity == "NOTICE");
    raise_notice(conn, capture, "DO $$ BEGIN RAISE NOTICE 'first'; RAISE NOTICE 'second'; END $$");
    check_callback(capture, 3);
    CHECK(capture.events[1].primary == "first");
    CHECK(capture.events[2].primary == "second");
    CHECK(capture.reentry_ok);
}

TEST_CASE("errors: processor") {
    spqtest::Cluster cluster("errors-processor");
    spqtest::Conn conn(cluster);
    Capture capture;
    SPQsetNoticeProcessor(conn, processor, &capture);
    raise_notice(conn, capture);
    check_callback(capture, 1);
    CHECK(capture.events[0].text == "NOTICE:  hi\n");
    { spqtest::Result setup(query(conn, "CREATE FUNCTION notice_context() RETURNS void LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE 'inside'; END $$", SPGRES_COMMAND_OK)); }
    // A receiver copies the real W field, then the default receiver routes to our processor.
    Capture diagnostic;
    auto default_receiver = SPQsetNoticeReceiver(conn, receiver, &diagnostic);
    SPQsetErrorContextVisibility(conn, SPQSHOW_CONTEXT_ALWAYS);
    raise_notice(conn, diagnostic, "SELECT notice_context()", SPGRES_TUPLES_OK);
    check_callback(diagnostic, 1);
    const std::string w = diagnostic.events[0].context;
    CHECK_FALSE(w.empty());
    CHECK(w.find("notice_context()") != std::string::npos);
    CHECK(w.find("RAISE") != std::string::npos);
    CHECK(diagnostic.events[0].text == "NOTICE:  inside\nCONTEXT:  " + w + "\n");
    SPQsetNoticeReceiver(conn, default_receiver, nullptr);
    for (auto cv : {SPQSHOW_CONTEXT_ALWAYS, SPQSHOW_CONTEXT_ERRORS, SPQSHOW_CONTEXT_NEVER}) {
        SPQsetErrorContextVisibility(conn, cv);
        raise_notice(conn, capture, "SELECT notice_context()", SPGRES_TUPLES_OK);
        CHECK(capture.events.back().text == "NOTICE:  inside\n" +
            (cv == SPQSHOW_CONTEXT_ALWAYS ? "CONTEXT:  " + w + "\n" : ""));
    }
    check_callback(capture, 4);
}

TEST_CASE("errors: setters return the previous hook") {
    spqtest::Cluster cluster("errors-hooks");
    spqtest::Conn conn(cluster);
    Capture a, b, ignored, processed;
    auto default_receiver = SPQsetNoticeReceiver(conn, receiver, &a);
    REQUIRE(default_receiver != nullptr);
    auto default_processor = SPQsetNoticeProcessor(conn, processor, &processed);
    REQUIRE(default_processor != nullptr);
    CHECK(SPQsetNoticeReceiver(conn, receiver_b, &b) == receiver);
    CHECK(SPQsetNoticeReceiver(conn, nullptr, &ignored) == receiver_b);
    raise_notice(conn, b);
    check_callback(b, 1);
    CHECK(a.events.empty()); CHECK(ignored.events.empty()); CHECK(processed.events.empty());
    CHECK(SPQsetNoticeReceiver(conn, default_receiver, nullptr) == receiver_b);
    CHECK(SPQsetNoticeProcessor(conn, processor_b, &a) == processor);
    CHECK(SPQsetNoticeProcessor(conn, nullptr, &ignored) == processor_b);
    raise_notice(conn, a);
    check_callback(a, 1);
    CHECK(a.events[0].text == "NOTICE:  hi\n");
    CHECK(ignored.events.empty()); CHECK(processed.events.empty());
    CHECK(SPQsetNoticeReceiver(conn, nullptr, &ignored) == default_receiver);
    CHECK(SPQsetNoticeProcessor(conn, default_processor, nullptr) == processor_b);
}

TEST_CASE("errors: internal notice") {
    spqtest::Cluster cluster("errors-internal");
    spqtest::Conn conn(cluster);
    Capture capture;
    SPQsetNoticeReceiver(conn, receiver, &capture);
    spqtest::Result r(query(conn, "SELECT generate_series(1,3)"));
    REQUIRE(SPQntuples(r) == 3); REQUIRE(SPQnfields(r) == 1); REQUIRE(SPQnparams(r) == 0);
    CHECK(SPQgetvalue(r, 5, 0) == nullptr);
    CHECK(SPQgetvalue(r, 0, 5) == nullptr);
    CHECK(SPQparamtype(r, 5) == SPQInvalidOid);
    check_callback(capture, 3);
    const char *expected[] = {"row number 5 is out of range 0..2", "column number 5 is out of range 0..0", "parameter number 5 is out of range 0..-1"};
    for (size_t i = 0; i < 3; ++i) {
        CHECK(capture.events[i].status == SPGRES_NONFATAL_ERROR);
        CHECK(capture.events[i].text == std::string(expected[i]) + "\n");
        CHECK(capture.events[i].primary == expected[i]);
        CHECK(capture.events[i].severity == "NOTICE");
        CHECK(capture.events[i].localized == "NOTICE");
    }
}

TEST_CASE("errors: results keep their hooks") {
    spqtest::Cluster cluster("errors-snapshots");
    spqtest::Conn conn(cluster);
    Capture a, b, pa, pb;
    auto default_receiver = SPQsetNoticeReceiver(conn, receiver, &a);
    spqtest::Result old(query(conn, "SELECT 1"));
    SPQsetNoticeReceiver(conn, receiver_b, &b);
    spqtest::Result newer(query(conn, "SELECT 2"));
    CHECK(SPQgetvalue(old, 5, 0) == nullptr);
    check_callback(a, 1); CHECK(b.events.empty());
    CHECK(SPQgetvalue(newer, 5, 0) == nullptr);
    check_callback(b, 1);
    SPQsetNoticeReceiver(conn, default_receiver, nullptr);
    SPQsetNoticeProcessor(conn, processor, &pa);
    spqtest::Result proc_old(query(conn, "SELECT 1"));
    SPQsetNoticeProcessor(conn, processor_b, &pb);
    spqtest::Result proc_new(query(conn, "SELECT 2"));
    CHECK(SPQgetvalue(proc_old, 5, 0) == nullptr);
    check_callback(pa, 1); CHECK(pb.events.empty());
    CHECK(SPQgetvalue(proc_new, 5, 0) == nullptr);
    check_callback(pb, 1);
    SPQfinish(conn); conn.c = nullptr;
    CHECK(SPQgetvalue(old, 5, 0) == nullptr);
    CHECK(SPQgetvalue(newer, 5, 0) == nullptr);
    CHECK(SPQgetvalue(proc_old, 5, 0) == nullptr);
    CHECK(SPQgetvalue(proc_new, 5, 0) == nullptr);
    check_callback(a, 2); check_callback(b, 2); check_callback(pa, 2); check_callback(pb, 2);
    for (const auto *c : {&a, &b, &pa, &pb})
        for (const auto &e : c->events) CHECK(e.text == "row number 5 is out of range 0..0\n");
}

TEST_CASE("errors: null connection") {
    spqtest::Cluster cluster("errors-null");
    Capture a, b;
    CHECK(SPQsetNoticeReceiver(nullptr, receiver, &a) == nullptr);
    CHECK(SPQsetNoticeProcessor(nullptr, processor, &a) == nullptr);
    CHECK(SPQsetErrorVerbosity(nullptr, SPQERRORS_VERBOSE) == SPQERRORS_DEFAULT);
    CHECK(SPQsetErrorContextVisibility(nullptr, SPQSHOW_CONTEXT_ALWAYS) == SPQSHOW_CONTEXT_ERRORS);
    spqtest::Conn bad(cluster, "not_a_keyword=bad");
    REQUIRE(bad.c != nullptr); REQUIRE(SPQstatus(bad) == SPQ_CONNECTION_BAD);
    REQUIRE(SPQsetNoticeReceiver(bad, receiver, &a) != nullptr);
    CHECK(SPQsetNoticeReceiver(bad, receiver_b, &b) == receiver);
    CHECK(SPQsetNoticeReceiver(bad, nullptr, &a) == receiver_b);
    REQUIRE(SPQsetNoticeProcessor(bad, processor, &a) != nullptr);
    CHECK(SPQsetNoticeProcessor(bad, processor_b, &b) == processor);
    CHECK(SPQsetNoticeProcessor(bad, nullptr, &a) == processor_b);
    CHECK(bad.c->hooks.noticeRecArg == &b); CHECK(bad.c->hooks.noticeProcArg == &b);
    CHECK(SPQsetErrorVerbosity(bad, SPQERRORS_VERBOSE) == SPQERRORS_DEFAULT);
    CHECK(SPQsetErrorContextVisibility(bad, SPQSHOW_CONTEXT_ALWAYS) == SPQSHOW_CONTEXT_ERRORS);
    spqtest::Conn conn(cluster);
    spqtest::Result error(query(conn, syntax_sql, SPGRES_FATAL_ERROR));
    spqtest::Result ok(query(conn, "SELECT 1"));
    Fixture fallback({}, SPGRES_FATAL_ERROR);
    fallback.r.errMsg = const_cast<char *>("client failure\n");
    SPQsetNoticeReceiver(conn, receiver, &a); SPQsetNoticeProcessor(conn, processor, &a);
    const pid_t pid = fork();
    REQUIRE(pid >= 0);
    if (pid == 0) {
        alarm(10);
        if (SPQsetErrorVerbosity(conn, SPQERRORS_VERBOSE) != SPQERRORS_DEFAULT ||
            SPQsetErrorContextVisibility(conn, SPQSHOW_CONTEXT_ALWAYS) != SPQSHOW_CONTEXT_ERRORS) _exit(11);
        if (SPQsetNoticeReceiver(conn, receiver_b, &b) != receiver ||
            SPQsetNoticeReceiver(conn, nullptr, &a) != receiver_b || conn.c->hooks.noticeRecArg != &b) _exit(12);
        if (SPQsetNoticeProcessor(conn, processor_b, &b) != processor ||
            SPQsetNoticeProcessor(conn, nullptr, &a) != processor_b || conn.c->hooks.noticeProcArg != &b) _exit(13);
        const char *state = SPQresultErrorField(error, 'C');
        if (!state || std::strcmp(state, "42601") != 0) _exit(14);
        if (SPQresultVerboseErrorMessage(error, SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_ERRORS) != nullptr) _exit(15);
        const SPGresult *inputs[] = {nullptr, ok.r, &fallback.r};
        const char *expected[] = {"PGresult is not an error result\n", "PGresult is not an error result\n", "client failure\n"};
        for (int i = 0; i < 3; ++i) {
            char *p = SPQresultVerboseErrorMessage(inputs[i], SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_ERRORS);
            if (!p || std::strcmp(p, expected[i]) != 0) _exit(16 + i);
            SPQfreemem(p);
        }
        fallback.r.errMsg = nullptr;
        char *p = SPQresultVerboseErrorMessage(&fallback.r, SPQERRORS_DEFAULT, SPQSHOW_CONTEXT_ERRORS);
        if (!p || std::strcmp(p, "no error message available\n") != 0) _exit(19);
        SPQfreemem(p);
        _exit(0);
    }
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited < 0 && errno == EINTR);
    REQUIRE(waited == pid); REQUIRE(WIFEXITED(status)); CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQstatus(conn) == SPQ_CONNECTION_OK);
    spqtest::Result parent(query(conn, "SELECT 1"));
    CHECK(std::strcmp(SPQgetvalue(parent, 0, 0), "1") == 0);
}
