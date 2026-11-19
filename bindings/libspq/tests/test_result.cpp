#include <cstring>
#include <string>

#include "spqtest.h"

TEST_CASE("result: values") {
    spqtest::Cluster cluster("result-values");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT 'a', NULL::text, ''") == 1);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(result) == 1);
    REQUIRE(SPQnfields(result) == 3);
    const char *expected[] = {"a", "", ""};
    const int lengths[] = {1, 0, 0};
    const int nulls[] = {0, 1, 0};
    for (int col = 0; col < 3; ++col) {
        CHECK(SPQgetlength(result, 0, col) == lengths[col]);
        CHECK(SPQgetisnull(result, 0, col) == nulls[col]);
        const char *value = SPQgetvalue(result, 0, col);
        REQUIRE(value != nullptr);
        CHECK(std::strcmp(value, expected[col]) == 0);
        CHECK(value[lengths[col]] == '\0');
    }
    CHECK(SPQgetvalue(result, 0, 1) != SPQgetvalue(result, 0, 2));
    const int coordinates[][2] = {{-1, 0}, {1, 0}, {0, -1}, {0, 3}};
    for (const auto &coordinate : coordinates) {
        CHECK(SPQgetvalue(result, coordinate[0], coordinate[1]) == nullptr);
        CHECK(SPQgetlength(result, coordinate[0], coordinate[1]) == 0);
        CHECK(SPQgetisnull(result, coordinate[0], coordinate[1]) == 1);
    }
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("result: several rows") {
    spqtest::Cluster cluster("result-several-rows");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT generate_series(1,1000)") == 1);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(result) == 1000);
    REQUIRE(SPQnfields(result) == 1);
    for (int row = 0; row < 1000; ++row) {
        const std::string expected = std::to_string(row + 1);
        const char *value = SPQgetvalue(result, row, 0);
        REQUIRE(value != nullptr);
        CHECK(SPQgetisnull(result, row, 0) == 0);
        CHECK(SPQgetlength(result, row, 0) == static_cast<int>(expected.size()));
        CHECK(std::memcmp(value, expected.data(), expected.size()) == 0);
        CHECK(value[expected.size()] == '\0');
    }
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("result: survives finish") {
    spqtest::Cluster cluster("result-survives-finish");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT 'retained result'") == 1);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQgetResult(conn) == nullptr);
    SPQfinish(conn);
    conn.c = nullptr;
    CHECK(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    CHECK(SPQntuples(result) == 1);
    CHECK(SPQnfields(result) == 1);
    CHECK(SPQgetlength(result, 0, 0) == 15);
    CHECK(SPQgetisnull(result, 0, 0) == 0);
    const char *value = SPQgetvalue(result, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, "retained result") == 0);
}

TEST_CASE("result: clear null") {
    spqtest::Cluster cluster("result-clear-null");
    SPQclear(nullptr);
}

TEST_CASE("result: error") {
    spqtest::Cluster cluster("result-error");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT * FROM cabi_result_missing_table") == 1);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    CHECK(SPQresultStatus(result) == SPGRES_FATAL_ERROR);
    const char *message = SPQresultErrorMessage(result);
    REQUIRE(message != nullptr);
    CHECK(std::strncmp(message, "ERROR:  ", 8) == 0);
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("result: command status") {
    spqtest::Cluster cluster("result-command-status");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "CREATE TABLE cabi_command_status (id integer)") == 1);
    spqtest::Result created(SPQgetResult(conn));
    REQUIRE(created.r != nullptr);
    CHECK(SPQresultStatus(created) == SPGRES_COMMAND_OK);
    const char *tag = SPQcmdStatus(created);
    REQUIRE(tag != nullptr);
    CHECK(std::strcmp(tag, "CREATE TABLE") == 0);
    REQUIRE(SPQgetResult(conn) == nullptr);
    REQUIRE(SPQsendQuery(conn, "SELECT * FROM (VALUES (1), (2), (3)) AS t(id)") == 1);
    spqtest::Result selected(SPQgetResult(conn));
    REQUIRE(selected.r != nullptr);
    CHECK(SPQresultStatus(selected) == SPGRES_TUPLES_OK);
    CHECK(SPQntuples(selected) == 3);
    tag = SPQcmdStatus(selected);
    REQUIRE(tag != nullptr);
    CHECK(std::strcmp(tag, "SELECT 3") == 0);
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("result: null result") {
    spqtest::Cluster cluster("result-null-result");
    CHECK(SPQresultStatus(nullptr) == SPGRES_FATAL_ERROR);
    CHECK(SPQntuples(nullptr) == 0);
    CHECK(SPQnfields(nullptr) == 0);
    CHECK(SPQgetvalue(nullptr, 0, 0) == nullptr);
    CHECK(SPQgetlength(nullptr, 0, 0) == 0);
    CHECK(SPQgetisnull(nullptr, 0, 0) == 1);
    const char *message = SPQresultErrorMessage(nullptr);
    REQUIRE(message != nullptr);
    CHECK(std::strcmp(message, "") == 0);
    CHECK(SPQcmdStatus(nullptr) == nullptr);
}
