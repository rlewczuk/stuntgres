#include <cstring>
#include <string>

#include "spqtest.h"

TEST_CASE("connect: ok") {
    spqtest::Cluster cluster("connect-ok");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    CHECK(std::strcmp(SPQerrorMessage(conn), "") == 0);
    CHECK(std::strcmp(SPQdb(conn), "app") == 0);
    CHECK(std::strcmp(SPQuser(conn), "alice") == 0);
    CHECK(std::strcmp(SPQhost(conn), cluster.host.c_str()) == 0);
    CHECK(std::strcmp(SPQport(conn), "5432") == 0);
    CHECK(std::strcmp(SPQpass(conn), "") == 0);
    CHECK(std::strcmp(SPQoptions(conn), "") == 0);
    CHECK(SPQsocket(conn) >= 0);
    CHECK(SPQbackendPID(conn) >= 2);
    CHECK(SPQprotocolVersion(conn) == 3);
    CHECK(SPQserverVersion(conn) == 180000);
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_IDLE);
}

TEST_CASE("connect: parameter status") {
    spqtest::Cluster cluster("connect-parameters");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    const char *version = SPQparameterStatus(conn, "server_version");
    REQUIRE(version != nullptr);
    CHECK(std::strcmp(version, "18.0") == 0);
    const char *encoding = SPQparameterStatus(conn, "client_encoding");
    REQUIRE(encoding != nullptr);
    CHECK(std::strcmp(encoding, "UTF8") == 0);
    CHECK(SPQparameterStatus(conn, "no_such_parameter") == nullptr);
    CHECK(SPQparameterStatus(conn, nullptr) == nullptr);
    CHECK(std::strcmp(version, "18.0") == 0);
    encoding = SPQparameterStatus(conn, "client_encoding");
    REQUIRE(encoding != nullptr);
    CHECK(std::strcmp(encoding, "UTF8") == 0);
    CHECK(std::strcmp(version, "18.0") == 0);
    version = SPQparameterStatus(conn, "server_version");
    REQUIRE(version != nullptr);
    CHECK(std::strcmp(version, "18.0") == 0);
}

TEST_CASE("connect: bad conninfo") {
    spqtest::Cluster cluster("connect-bad-conninfo");
    SPGconn *conn = SPQconnectdb("nonsense");
    REQUIRE(conn != nullptr);
    CHECK(SPQstatus(conn) == SPQ_CONNECTION_BAD);
    CHECK(std::strcmp(SPQerrorMessage(conn),
                      "missing \"=\" after \"nonsense\" in connection info string\n") == 0);
    CHECK(SPQsocket(conn) == -1);
    CHECK(SPQtransactionStatus(conn) == SPQTRANS_UNKNOWN);
    CHECK(SPQprotocolVersion(conn) == 0);
    CHECK(SPQserverVersion(conn) == 0);
    CHECK(SPQbackendPID(conn) == 0);
    SPQfinish(conn);
}

TEST_CASE("connect: rejected by the engine") {
    spqtest::Cluster cluster("connect-rejected");
    spqtest::Conn conn(cluster, "dbname=app user=alice options='-c no_such_setting=1'");
    REQUIRE(conn.c != nullptr);
    CHECK(SPQstatus(conn) == SPQ_CONNECTION_BAD);
    const char *error = SPQerrorMessage(conn);
    REQUIRE(error != nullptr);
    const std::string message(error);
    const std::string prefix = "connection to server at \"" + cluster.host + "\", port 5432";
    CHECK(message.find(prefix) == 0);
    CHECK(message.find("failed: FATAL:") != std::string::npos);
    CHECK(message.find("unrecognized configuration parameter \"no_such_setting\"") !=
          std::string::npos);
    REQUIRE_FALSE(message.empty());
    CHECK(message.back() == '\n');
    CHECK(SPQsocket(conn) == -1);
}

TEST_CASE("connect: null connection") {
    spqtest::Cluster cluster("connect-null");
    CHECK(SPQstatus(nullptr) == SPQ_CONNECTION_BAD);
    CHECK(SPQtransactionStatus(nullptr) == SPQTRANS_UNKNOWN);
    CHECK(std::strcmp(SPQerrorMessage(nullptr), "connection pointer is NULL\n") == 0);
    CHECK(SPQdb(nullptr) == nullptr);
    CHECK(SPQuser(nullptr) == nullptr);
    CHECK(SPQpass(nullptr) == nullptr);
    CHECK(SPQhost(nullptr) == nullptr);
    CHECK(SPQport(nullptr) == nullptr);
    CHECK(SPQoptions(nullptr) == nullptr);
    CHECK(SPQparameterStatus(nullptr, "server_version") == nullptr);
    CHECK(SPQparameterStatus(nullptr, nullptr) == nullptr);
    CHECK(SPQprotocolVersion(nullptr) == 0);
    CHECK(SPQserverVersion(nullptr) == 0);
    CHECK(SPQbackendPID(nullptr) == 0);
    CHECK(SPQsocket(nullptr) == -1);
    SPGconn *defaults = SPQconnectdb(nullptr);
    REQUIRE(defaults != nullptr);
    CHECK(SPQstatus(defaults) == SPQ_CONNECTION_OK);
    SPQfinish(defaults);
}

TEST_CASE("connect: strings stay valid") {
    spqtest::Cluster cluster("connect-strings");
    spqtest::Conn conn(cluster);
    REQUIRE(conn.c != nullptr);
    REQUIRE(SPQstatus(conn) == SPQ_CONNECTION_OK);
    char *db = SPQdb(conn);
    REQUIRE(db != nullptr);
    const std::string expected("app");
    REQUIRE(std::strcmp(db, expected.c_str()) == 0);
    CHECK(std::strcmp(SPQuser(conn), "alice") == 0);
    CHECK(std::strcmp(SPQhost(conn), cluster.host.c_str()) == 0);
    CHECK(std::strcmp(db, expected.c_str()) == 0);
}

TEST_CASE("connect: two clusters") {
    spqtest::Cluster first("connect-cluster-one");
    spqtest::Cluster second("connect-cluster-two");
    REQUIRE(first.host != second.host);
    spqtest::Conn a(first, "dbname=postgres user=postgres");
    spqtest::Conn b(second, "dbname=postgres user=postgres");
    REQUIRE(a.c != nullptr);
    REQUIRE(b.c != nullptr);
    REQUIRE(a.c != b.c);
    REQUIRE(SPQstatus(a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(b) == SPQ_CONNECTION_OK);
    const int first_pid = SPQbackendPID(a);
    const int second_pid = SPQbackendPID(b);
    CHECK(first_pid == 2);
    CHECK(second_pid == 2);
    spqtest::Conn next_a(first, "dbname=postgres user=postgres");
    spqtest::Conn next_b(second, "dbname=postgres user=postgres");
    REQUIRE(next_a.c != nullptr);
    REQUIRE(next_b.c != nullptr);
    REQUIRE(SPQstatus(next_a) == SPQ_CONNECTION_OK);
    REQUIRE(SPQstatus(next_b) == SPQ_CONNECTION_OK);
    CHECK(SPQbackendPID(next_a) == 3);
    CHECK(SPQbackendPID(next_b) == 3);
    CHECK(SPQbackendPID(next_a) != first_pid);
    CHECK(SPQbackendPID(next_b) != second_pid);
}

TEST_CASE("connect: finish null") {
    spqtest::Cluster cluster("connect-finish-null");
    SPQfinish(nullptr);
}
