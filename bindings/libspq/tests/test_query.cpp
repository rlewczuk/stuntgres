#include <cstring>
#include <string>

#include "spqtest.h"

TEST_CASE("query: one result per statement") {
    spqtest::Cluster cluster("query-one-per-statement");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT 1; SELECT 2") == 1);
    for (int i = 1; i <= 2; ++i) {
        spqtest::Result result(SPQgetResult(conn));
        REQUIRE(result.r != nullptr);
        CHECK(SPQresultStatus(result) == SPGRES_TUPLES_OK);
        REQUIRE(SPQntuples(result) == 1);
        REQUIRE(SPQnfields(result) == 1);
        const char *value = SPQgetvalue(result, 0, 0);
        REQUIRE(value != nullptr);
        CHECK(std::strcmp(value, std::to_string(i).c_str()) == 0);
    }
    CHECK(SPQgetResult(conn) == nullptr);
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("query: empty") {
    spqtest::Cluster cluster("query-empty");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "") == 1);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    CHECK(SPQresultStatus(result) == SPGRES_EMPTY_QUERY);
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("query: error stops the batch") {
    spqtest::Cluster cluster("query-error-stops-batch");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn,
        "SELECT 1; SELECT * FROM cabi_query_missing_table; SELECT 2") == 1);
    spqtest::Result first(SPQgetResult(conn));
    REQUIRE(first.r != nullptr);
    CHECK(SPQresultStatus(first) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(first) == 1);
    const char *value = SPQgetvalue(first, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, "1") == 0);
    spqtest::Result error(SPQgetResult(conn));
    REQUIRE(error.r != nullptr);
    CHECK(SPQresultStatus(error) == SPGRES_FATAL_ERROR);
    REQUIRE(SPQgetResult(conn) == nullptr);
    REQUIRE(SPQsendQuery(conn, "SELECT 3") == 1);
    spqtest::Result resumed(SPQgetResult(conn));
    REQUIRE(resumed.r != nullptr);
    CHECK(SPQresultStatus(resumed) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(resumed) == 1);
    value = SPQgetvalue(resumed, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, "3") == 0);
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("query: busy") {
    spqtest::Cluster cluster("query-busy");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT 1") == 1);
    CHECK(SPQsendQuery(conn, "SELECT 2") == 0);
    CHECK(std::strcmp(SPQerrorMessage(conn),
                      "another command is already in progress\n") == 0);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    CHECK(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(result) == 1);
    const char *value = SPQgetvalue(result, 0, 0);
    REQUIRE(value != nullptr);
    CHECK(std::strcmp(value, "1") == 0);
    CHECK(SPQgetResult(conn) == nullptr);
}

TEST_CASE("query: null query") {
    spqtest::Cluster cluster("query-null-query");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(SPQsendQuery(conn, nullptr) == 0);
    CHECK(std::strcmp(SPQerrorMessage(conn),
                      "command string is a null pointer\n") == 0);
    CHECK(SPQgetResult(conn) == nullptr);
    CHECK(SPQsendQuery(nullptr, "SELECT 1") == 0);
    CHECK(SPQsendQuery(nullptr, nullptr) == 0);
    CHECK(SPQgetResult(nullptr) == nullptr);
}

TEST_CASE("query: large") {
    spqtest::Cluster cluster("query-large");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    REQUIRE(SPQsendQuery(conn, "SELECT generate_series(1,100000)") == 1);
    spqtest::Result result(SPQgetResult(conn));
    REQUIRE(result.r != nullptr);
    REQUIRE(SPQresultStatus(result) == SPGRES_TUPLES_OK);
    REQUIRE(SPQntuples(result) == 100000);
    REQUIRE(SPQnfields(result) == 1);
    for (int row = 0; row < 100000; ++row) {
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

TEST_CASE("query: startup notice") {
    spqtest::Cluster cluster("query-startup-notice");
    const std::string application_name(70, 'a');
    const std::string options =
        "dbname=app user=alice application_name=" + application_name;
    spqtest::Conn conn(cluster, options.c_str());
    REQUIRE(conn.c != nullptr);
    CHECK(SPQstatus(conn) == SPQ_CONNECTION_OK);
    const char *name = SPQparameterStatus(conn, "application_name");
    REQUIRE(name != nullptr);
    CHECK(std::strlen(name) <= 63);
}
