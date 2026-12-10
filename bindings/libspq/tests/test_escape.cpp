#include <array>
#include <cerrno>
#include <climits>
#include <csignal>
#include <cstring>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>

#include "spqtest.h"

namespace {
struct Owned {
    void *p;
    explicit Owned(void *value) : p(value) {}
    ~Owned() { SPQfreemem(p); }
    Owned(const Owned &) = delete;
    Owned &operator=(const Owned &) = delete;
};

template <size_t N>
void expect_bytes(const void *actual, const char (&expected)[N]) {
    REQUIRE(actual != nullptr);
    CHECK(std::memcmp(actual, expected, N - 1) == 0);
    CHECK(static_cast<const unsigned char *>(actual)[N - 1] == 0);
}

template <size_t N>
void expect_owned(void *actual, const char (&expected)[N]) {
    Owned allocation(actual);
    expect_bytes(allocation.p, expected);
}

void expect_null(void *actual) {
    Owned allocation(actual);
    CHECK(allocation.p == nullptr);
}

void setting(SPGconn *conn, const char *sql) {
    spqtest::Result result(SPQexec(conn, sql));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_COMMAND_OK);
}

void setup(SPGconn *conn) {
    REQUIRE(conn != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    setting(conn, "SET client_encoding = 'UTF8'");
    setting(conn, "SET standard_conforming_strings = on");
}

template <size_t N>
void expect_string(SPGconn *conn, const char *input, size_t length,
                   const char (&expected)[N], int error = 0, bool optional = false) {
    char output[64];
    std::memset(output, 0x55, sizeof output);
    int got_error = -1;
    CHECK(SPQescapeStringConn(conn, output, input, length,
                              optional ? nullptr : &got_error) == N - 1);
    if (!optional) CHECK(got_error == error);
    expect_bytes(output, expected);
    CHECK(output[N] == 0x55);
}

template <size_t N>
void expect_static_string(const char *input, size_t length, const char (&expected)[N]) {
    char output[64];
    std::memset(output, 0x55, sizeof output);
    CHECK(SPQescapeString(output, input, length) == N - 1);
    expect_bytes(output, expected);
    CHECK(output[N] == 0x55);
}

void child_timeout(int) { _exit(90); }

struct Threads {
    std::array<std::thread, 2> workers;
    void join() {
        for (auto &worker : workers)
            if (worker.joinable()) worker.join();
    }
    ~Threads() { join(); }
};
}

TEST_CASE("escape: literal") {
    spqtest::Cluster cluster("escape-literal");
    spqtest::Conn conn(cluster);
    setup(conn);
    expect_owned(SPQescapeLiteral(conn, "O'Reilly", 8), "'O''Reilly'");
    expect_owned(SPQescapeLiteral(conn, "a\\b", 3), " E'a\\\\b'");
    expect_owned(SPQescapeLiteral(conn, "", 0), "''");
}

TEST_CASE("escape: identifier") {
    spqtest::Cluster cluster("escape-identifier");
    spqtest::Conn conn(cluster);
    setup(conn);
    expect_owned(SPQescapeIdentifier(conn, "a\"b", 3), "\"a\"\"b\"");
    expect_owned(SPQescapeIdentifier(conn, "a'\\b", 4), "\"a'\\b\"");
    expect_owned(SPQescapeIdentifier(conn, "", 0), "\"\"");
}

TEST_CASE("escape: string conn") {
    spqtest::Cluster cluster("escape-string-conn");
    spqtest::Conn conn(cluster);
    setup(conn);
    expect_string(conn, "a'b\\c", 5, "a''b\\c");
    expect_string(conn, "a'b\\c", 5, "a''b\\c", 0, true);
    expect_string(conn, "", 0, "");
    setting(conn, "SET standard_conforming_strings = off");
    expect_string(conn, "a'b\\c", 5, "a''b\\\\c");
    expect_string(conn, "a'b\\c", 5, "a''b\\\\c", 0, true);
}

TEST_CASE("escape: multibyte") {
    spqtest::Cluster cluster("escape-multibyte");
    spqtest::Conn conn(cluster);
    setup(conn);
    expect_string(conn, "\xff'", 2, "\xc0 \x27\x27", 1);
    CHECK(std::strcmp(SPQerrorMessage(conn), "invalid multibyte character\n") == 0);
    expect_string(conn, "\xff'", 2, "\xc0 \x27\x27", 1, true);
    CHECK(std::strcmp(SPQerrorMessage(conn), "invalid multibyte character\n") == 0);
    expect_string(conn, "\xe2\x82", 2, "\xc0 \xc0 ", 1);
    CHECK(std::strcmp(SPQerrorMessage(conn), "incomplete multibyte character\n") == 0);
    expect_string(conn, "\xff\xe2", 2, "\xc0 \xc0 ", 1);
    CHECK(std::strcmp(SPQerrorMessage(conn), "invalid multibyte character\n") == 0);
    // REL_18_6 distinguishes an initial short character from a later short suffix.
    const struct { const char *input; size_t length; const char *message; } bad[] = {
        {"\xe2\x82", 2, "incomplete multibyte character\n"},
        {"a\xe2\x82", 3, "incomplete multibyte character\n"},
        {"\xc2\xa2\xe2\x82", 4, "invalid multibyte character\n"},
    };
    for (const auto &row : bad) {
        expect_null(SPQescapeLiteral(conn, row.input, row.length));
        CHECK(std::strcmp(SPQerrorMessage(conn), row.message) == 0);
        expect_null(SPQescapeIdentifier(conn, row.input, row.length));
        CHECK(std::strcmp(SPQerrorMessage(conn), row.message) == 0);
    }
    expect_string(conn, "\xc2\xa2\xef\xbf\xbd", 5, "\xc2\xa2\xef\xbf\xbd");
    expect_owned(SPQescapeLiteral(conn, "\xc2\xa2", 2), "'\xc2\xa2'");
    expect_owned(SPQescapeIdentifier(conn, "\xc2\xa2", 2), "\"\xc2\xa2\"");
    setting(conn, "SET client_encoding = 'SJIS'");
    setting(conn, "SET standard_conforming_strings = off");
    expect_string(conn, "\x81\x5c", 2, "\x81\x5c");
    expect_owned(SPQescapeLiteral(conn, "\x81\x5c", 2), "'\x81\x5c'");
    expect_owned(SPQescapeIdentifier(conn, "\x81\x5c", 2), "\"\x81\x5c\"");
}

TEST_CASE("escape: string static") {
    spqtest::Cluster cluster("escape-string-static");
    spqtest::Conn conn(cluster);
    setup(conn);
    expect_static_string("a'b\\c", 5, "a''b\\c");
    expect_static_string("", 0, "");
    setting(conn, "SET standard_conforming_strings = off");
    expect_static_string("a'b\\c", 5, "a''b\\\\c");
    setting(conn, "SET client_encoding = 'UTF8'");
    expect_static_string("\xc2\xa2", 2, "\xc2\xa2");
    expect_static_string("\xff'", 2, "\xc0 \x27\x27");
    setting(conn, "SET client_encoding = 'SJIS'");
    expect_static_string("\x81\x5c", 2, "\x81\x5c");
}

TEST_CASE("escape: bytea conn") {
    spqtest::Cluster cluster("escape-bytea-conn");
    spqtest::Conn conn(cluster);
    setup(conn);
    const unsigned char input[] = {0, 0xff};
    size_t length = 0;
    expect_owned(SPQescapeByteaConn(conn, input, sizeof input, &length), "\\x00ff");
    CHECK(length == 7);
    expect_owned(SPQescapeByteaConn(conn, input, sizeof input, nullptr), "\\x00ff");
    expect_owned(SPQescapeByteaConn(conn, nullptr, 0, &length), "\\x");
    CHECK(length == 3);
    setting(conn, "SET standard_conforming_strings = off");
    expect_owned(SPQescapeByteaConn(conn, input, sizeof input, &length), "\\\\x00ff");
    CHECK(length == 8);
}

TEST_CASE("escape: bytea static") {
    spqtest::Cluster cluster("escape-bytea-static");
    spqtest::Conn conn(cluster);
    setup(conn);
    const unsigned char input[] = {0, 0x27, 0x5c, 0xff};
    size_t length = 0;
    expect_owned(SPQescapeBytea(input, sizeof input, &length), "\\000''\\\\\\377");
    CHECK(length == 13);
    expect_owned(SPQescapeBytea(input, sizeof input, nullptr), "\\000''\\\\\\377");
    expect_owned(SPQescapeBytea(input, 0, &length), "");
    CHECK(length == 1);
    expect_owned(SPQescapeBytea(nullptr, 0, &length), "");
    CHECK(length == 1);
    setting(conn, "SET standard_conforming_strings = off");
    expect_owned(SPQescapeBytea(input, sizeof input, &length), "\\\\000''\\\\\\\\\\\\377");
    CHECK(length == 17);
}

TEST_CASE("escape: unescape") {
    spqtest::Cluster cluster("escape-unescape");
    const struct { const char *input; const char *expected; size_t length; } rows[] = {
        {"\\x410042", "A\0B", 3}, {"\\000\\\\\\377", "\0\\\xff", 3},
        {"\\x1g23", "\x23", 1}, {"\\x123", "\x12", 1},
        {"\\400", "400", 3}, {"\\q", "q", 1},
        {"a\\", "a", 1}, {"''", "''", 2}, {"", "", 0},
    };
    for (const auto &row : rows) {
        size_t length = 99;
        Owned result(SPQunescapeBytea(reinterpret_cast<const unsigned char *>(row.input), &length));
        REQUIRE(result.p != nullptr);
        CHECK(length == row.length);
        CHECK(std::memcmp(result.p, row.expected, row.length) == 0);
        CHECK(static_cast<unsigned char *>(result.p)[row.length] == 0);
    }
    size_t length = 99;
    expect_null(SPQunescapeBytea(nullptr, &length));
    expect_owned(SPQunescapeBytea(reinterpret_cast<const unsigned char *>("\\x410042"), nullptr), "A\0B");
}

TEST_CASE("escape: input stops at NUL") {
    spqtest::Cluster cluster("escape-input-nul");
    spqtest::Conn conn(cluster);
    setup(conn);
    const char input[] = {'a', 0, static_cast<char>(0xff)};
    const size_t huge = static_cast<size_t>(INT_MAX) + 1;
    for (size_t maximum : {sizeof input, huge}) {
        expect_string(conn, input, maximum, "a");
        expect_static_string(input, maximum, "a");
        expect_owned(SPQescapeLiteral(conn, input, maximum), "'a'");
        expect_owned(SPQescapeIdentifier(conn, input, maximum), "\"a\"");
    }
    const char bounded[] = {'a', '\''};
    expect_string(conn, bounded, sizeof bounded, "a''");
    expect_static_string(bounded, sizeof bounded, "a''");
    expect_owned(SPQescapeLiteral(conn, bounded, sizeof bounded), "'a'''");
    expect_owned(SPQescapeIdentifier(conn, bounded, sizeof bounded), "\"a'\"");
    const unsigned char text[] = {'\\', 'x', '4', '1', 0, '4', '2', 0};
    size_t length = 99;
    expect_owned(SPQunescapeBytea(text, &length), "A");
    CHECK(length == 1);
}

TEST_CASE("escape: null connection") {
    spqtest::Cluster cluster("escape-null-connection");
    spqtest::Conn conn(cluster);
    setup(conn);
    char output[8] = "filled";
    int error = 0;
    CHECK(SPQescapeStringConn(nullptr, output, "a", 1, &error) == 0);
    CHECK(output[0] == 0);
    CHECK(error == 1);
    output[0] = 'x';
    CHECK(SPQescapeStringConn(nullptr, output, "a", 1, nullptr) == 0);
    CHECK(output[0] == 0);
    expect_null(SPQescapeLiteral(nullptr, "a", 1));
    expect_null(SPQescapeIdentifier(nullptr, "a", 1));
    const unsigned char input[] = {0xff};
    size_t length = 99;
    expect_null(SPQescapeByteaConn(nullptr, input, 1, &length));
    const size_t huge = static_cast<size_t>(INT_MAX) + 1;
    expect_null(SPQescapeByteaConn(conn, input, huge, &length));
    expect_null(SPQescapeBytea(input, huge, &length));
}

TEST_CASE("escape: null input") {
    spqtest::Cluster cluster("escape-null-input");
    spqtest::Conn conn(cluster);
    setup(conn);
    expect_null(SPQescapeLiteral(conn, nullptr, 0));
    expect_null(SPQescapeLiteral(conn, nullptr, 5));
    expect_null(SPQescapeIdentifier(conn, nullptr, 0));
    expect_null(SPQescapeIdentifier(conn, nullptr, 5));

    char out[8] = "filled";
    int err = 0;
    CHECK(SPQescapeStringConn(conn, out, nullptr, 5, &err) == 0);
    CHECK(out[0] == '\0');
    CHECK(err == 1);

    out[0] = 'x';
    err = 0;
    CHECK(SPQescapeStringConn(conn, out, nullptr, 0, &err) == 0);
    CHECK(out[0] == '\0');
    CHECK(err == 1);

    out[0] = 'x';
    CHECK(SPQescapeStringConn(conn, out, nullptr, 5, nullptr) == 0);
    CHECK(out[0] == '\0');

    err = 0;
    CHECK(SPQescapeStringConn(conn, nullptr, "a", 1, &err) == 0);
    CHECK(err == 1);
    CHECK(SPQescapeStringConn(conn, nullptr, "a", 1, nullptr) == 0);

    out[0] = 'x';
    CHECK(SPQescapeString(out, nullptr, 5) == 0);
    CHECK(out[0] == '\0');

    out[0] = 'x';
    CHECK(SPQescapeString(out, nullptr, 0) == 0);
    CHECK(out[0] == '\0');

    CHECK(SPQescapeString(nullptr, "a", 1) == 0);
}

TEST_CASE("escape: ownership") {
    spqtest::Cluster cluster("escape-ownership");
    spqtest::Conn conn(cluster);
    setup(conn);
    char literal_input[] = "O'Reilly";
    char identifier_input[] = "a\"b";
    unsigned char binary_input[] = {0, 0xff};
    unsigned char text_input[] = "\\x410042";
    Owned literal(SPQescapeLiteral(conn, literal_input, 8));
    Owned identifier(SPQescapeIdentifier(conn, identifier_input, 3));
    size_t conn_length = 0, static_length = 0, decoded_length = 0;
    Owned binary(SPQescapeByteaConn(conn, binary_input, 2, &conn_length));
    Owned legacy(SPQescapeBytea(binary_input, 2, &static_length));
    Owned decoded(SPQunescapeBytea(text_input, &decoded_length));
    CHECK(std::memcmp(literal_input, "O'Reilly", sizeof literal_input) == 0);
    CHECK(std::memcmp(identifier_input, "a\"b", sizeof identifier_input) == 0);
    CHECK(binary_input[0] == 0);
    CHECK(binary_input[1] == 0xff);
    CHECK(std::memcmp(text_input, "\\x410042", sizeof text_input) == 0);
    std::array<void *, 5> pointers{literal.p, identifier.p, binary.p, legacy.p, decoded.p};
    for (size_t i = 0; i < pointers.size(); ++i) {
        REQUIRE(pointers[i] != nullptr);
        for (size_t j = i + 1; j < pointers.size(); ++j) CHECK(pointers[i] != pointers[j]);
    }
    char caller_input[] = "a'b\\c";
    char caller_output[16] = {};
    int error = -1;
    CHECK(SPQescapeStringConn(conn, caller_output, caller_input, 5, &error) == 6);
    CHECK(error == 0);
    CHECK(std::memcmp(caller_input, "a'b\\c", sizeof caller_input) == 0);
    expect_string(conn, "other", 5, "other");
    expect_static_string(caller_input, 5, "a''b\\c");
    CHECK(std::memcmp(caller_input, "a'b\\c", sizeof caller_input) == 0);
    std::memset(literal_input, 'x', sizeof literal_input);
    std::memset(identifier_input, 'x', sizeof identifier_input);
    std::memset(binary_input, 'x', sizeof binary_input);
    std::memset(text_input, 'x', sizeof text_input);
    std::memset(caller_input, 'x', sizeof caller_input);
    SPQfinish(conn.c);
    conn.c = nullptr;
    expect_bytes(literal.p, "'O''Reilly'");
    expect_bytes(identifier.p, "\"a\"\"b\"");
    expect_bytes(binary.p, "\\x00ff");
    CHECK(conn_length == 7);
    expect_bytes(legacy.p, "\\000\\377");
    CHECK(static_length == 9);
    expect_bytes(decoded.p, "A\0B");
    CHECK(decoded_length == 3);
    expect_bytes(caller_output, "a''b\\c");
}

TEST_CASE("escape: fork") {
    spqtest::Cluster cluster("escape-fork");
    spqtest::Conn conn(cluster);
    setup(conn);
    const pid_t pid = fork();
    if (pid == 0) {
        if (std::signal(SIGALRM, child_timeout) == SIG_ERR) _exit(91);
        alarm(10);
        char output[8] = "filled";
        int error = 0;
        if (SPQescapeStringConn(conn, output, "a", 1, &error) != 0 || output[0] != 0 || error != 1) _exit(1);
        output[0] = 'x';
        if (SPQescapeString(output, "a", 1) != 0 || output[0] != 0) _exit(2);
        void *p = SPQescapeLiteral(conn, "a", 1);
        if (p) { SPQfreemem(p); _exit(3); }
        p = SPQescapeIdentifier(conn, "a", 1);
        if (p) { SPQfreemem(p); _exit(4); }
        const unsigned char input[] = {0, 0xff};
        size_t length = 99;
        p = SPQescapeByteaConn(conn, input, sizeof input, &length);
        if (p) { SPQfreemem(p); _exit(5); }
        p = SPQescapeBytea(input, sizeof input, &length);
        if (p) { SPQfreemem(p); _exit(6); }
        p = SPQunescapeBytea(reinterpret_cast<const unsigned char *>("\\x41"), &length);
        if (p) { SPQfreemem(p); _exit(7); }
        const char *message = SPQerrorMessage(conn);
        if (!message || std::strcmp(message, "libspq cannot be used in a process forked after the library was loaded\n") != 0) _exit(8);
        _exit(0);
    }
    REQUIRE(pid >= 0);
    int status = 0;
    pid_t waited;
    do { waited = waitpid(pid, &status, 0); } while (waited == -1 && errno == EINTR);
    REQUIRE(waited == pid);
    REQUIRE(WIFEXITED(status));
    CHECK(WEXITSTATUS(status) == 0);
    CHECK(SPQstatus(conn) == SPQ_CONNECTION_OK);
    expect_owned(SPQescapeLiteral(conn, "O'Reilly", 8), "'O''Reilly'");
}

TEST_CASE("escape: threads") {
    spqtest::Cluster cluster("escape-threads");
    spqtest::Conn utf8(cluster), sjis(cluster);
    setup(utf8);
    setup(sjis);
    setting(sjis, "SET client_encoding = 'SJIS'");
    setting(sjis, "SET standard_conforming_strings = off");
    std::array<SPGconn *, 2> connections{utf8.c, sjis.c};
    std::array<int, 2> completed{};
    Threads threads;
    for (size_t index = 0; index < connections.size(); ++index) {
        threads.workers[index] = std::thread([&, index] {
            SPGconn *conn = connections[index];
            const char *input = index == 0 ? "\xc2\xa2" : "\x81\x5c";
            const char *literal_expected = index == 0 ? "'\xc2\xa2'" : "'\x81\x5c'";
            const char *identifier_expected = index == 0 ? "\"\xc2\xa2\"" : "\"\x81\x5c\"";
            const char *string_expected = index == 0 ? "a''b\\c" : "a''b\\\\c";
            const char *bytea_expected = index == 0 ? "\\x00ff" : "\\\\x00ff";
            for (int iteration = 0; iteration < 200; ++iteration) {
                Owned literal(SPQescapeLiteral(conn, input, 2));
                Owned identifier(SPQescapeIdentifier(conn, input, 2));
                char output[16];
                int error = -1;
                const size_t count = SPQescapeStringConn(conn, output, "a'b\\c", 5, &error);
                char multibyte[8];
                int multibyte_error = -1;
                const size_t multibyte_count = SPQescapeStringConn(conn, multibyte, input, 2, &multibyte_error);
                const unsigned char raw[] = {0, 0xff};
                size_t length = 0;
                Owned bytea(SPQescapeByteaConn(conn, raw, sizeof raw, &length));
                if (!literal.p || !identifier.p || !bytea.p ||
                    std::memcmp(literal.p, literal_expected, 5) != 0 ||
                    std::memcmp(identifier.p, identifier_expected, 5) != 0 ||
                    count != (index == 0 ? 6u : 7u) || error != 0 ||
                    std::memcmp(output, string_expected, index == 0 ? 7 : 8) != 0 ||
                    multibyte_count != 2 || multibyte_error != 0 ||
                    std::memcmp(multibyte, input, 3) != 0 ||
                    length != (index == 0 ? 7u : 8u) ||
                    std::memcmp(bytea.p, bytea_expected, index == 0 ? 7 : 8) != 0) return;
                ++completed[index];
            }
        });
    }
    threads.join();
    CHECK(completed[0] == 200);
    CHECK(completed[1] == 200);
    // Connections created on this thread migrated sequentially to workers and back.
    expect_owned(SPQescapeLiteral(utf8, "O'Reilly", 8), "'O''Reilly'");
    expect_owned(SPQescapeIdentifier(sjis, "\x81\x5c", 2), "\"\x81\x5c\"");
}
